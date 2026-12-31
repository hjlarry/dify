package blob

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	cz "github.com/clickzetta/goclickzetta"
)

type clickVolume struct {
	db                            *sql.DB
	kind, name, tablePrefix, root string
}

func openClickVolume() (Store, error) {
	opt := func(name, def string) string {
		return cmp.Or(os.Getenv("CLICKZETTA_VOLUME_"+name), os.Getenv("CLICKZETTA_"+name), def)
	}
	cfg := cz.Config{
		UserName: opt("USERNAME", ""), Password: opt("PASSWORD", ""), Instance: opt("INSTANCE", ""),
		Workspace: opt("WORKSPACE", "quick_start"), VirtualCluster: opt("VCLUSTER", "default_ap"),
		Schema: opt("SCHEMA", "dify"), Service: opt("SERVICE", "api.clickzetta.com"), Params: map[string]*string{},
	}
	if !strings.Contains(cfg.Service, "://") {
		cfg.Service = "https://" + cfg.Service
	}
	u, err := url.Parse(cfg.Service)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Scheme != "https" && !loopbackHTTP(u) || cfg.UserName == "" || cfg.Password == "" || cfg.Instance == "" {
		return nil, errors.New("invalid ClickZetta Volume credentials or service")
	}
	cfg.Protocol = u.Scheme
	cfg.Service = strings.TrimRight(cfg.Service, "/")
	v := &clickVolume{
		kind:        cmp.Or(os.Getenv("CLICKZETTA_VOLUME_TYPE"), "table"),
		name:        os.Getenv("CLICKZETTA_VOLUME_NAME"),
		tablePrefix: cmp.Or(os.Getenv("CLICKZETTA_VOLUME_TABLE_PREFIX"), "dataset_"),
		root:        cmp.Or(os.Getenv("CLICKZETTA_VOLUME_DIFY_PREFIX"), "dify_km"),
	}
	if !fs.ValidPath(v.root) || v.root == "." || strings.ContainsAny(v.root, "\\\x00") {
		return nil, ErrKey
	}
	switch v.kind {
	case "user":
	case "table":
		if !volumeID.MatchString(v.tablePrefix) {
			return nil, ErrKey
		}
	case "external":
		if !volumeID.MatchString(v.name) {
			return nil, ErrKey
		}
	default:
		return nil, errors.New("invalid ClickZetta Volume type")
	}
	v.db = sql.OpenDB(cz.NewConnector(cz.ClickzettaDriver{}, cfg))
	v.db.SetMaxOpenConns(8)
	v.db.SetConnMaxIdleTime(5 * time.Minute)
	return bucketStore{"clickzetta-volume", v}, nil
}

func (v *clickVolume) Close() error { return v.db.Close() }

var volumeID = regexp.MustCompile(`^[A-Za-z_][A-Za-z_0-9-]*$`)

type volumePath struct {
	clause, physical, logicalPrefix, physicalPrefix, table string
}

// Table mode consumes the first path component. The release stored certain
// categories together under USER VOLUME, without the category in the path.
func (v *clickVolume) resolve(key string) (volumePath, error) {
	if v.kind == "external" {
		return volumePath{clause: "VOLUME " + volumeIdent(v.name), physical: key}, nil
	}
	p := volumePath{clause: "USER VOLUME", physicalPrefix: v.root + "/"}
	if v.kind == "table" {
		root, rest, ok := strings.Cut(key, "/")
		table := "default_dataset"
		if ok {
			p.logicalPrefix = root + "/"
			key = rest
			dataset := strings.TrimPrefix(root, v.tablePrefix)
			switch dataset {
			case "upload_files", "temp", "cache", "tools", "website_files", "privkeys":
				p.physical = p.physicalPrefix + key
				return p, nil
			}
			table = v.tablePrefix + dataset
		}
		if !volumeID.MatchString(table) {
			return volumePath{}, ErrKey
		}
		p.table = volumeIdent(table)
		p.clause = "TABLE VOLUME " + p.table
		p.physicalPrefix = ""
	}
	p.physical = p.physicalPrefix + key
	return p, nil
}

func volumeIdent(name string) string {
	if strings.Contains(name, "-") {
		return "`" + name + "`"
	}
	return name
}

func volumeFailure(ctx context.Context) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	// Driver errors may contain presigned locations or host paths.
	return errors.New("ClickZetta Volume operation failed")
}

func (v *clickVolume) entries(ctx context.Context, p volumePath, exact bool, visit func(string, int64) error) error {
	query := "LIST " + p.clause
	var args []any
	if exact {
		query += " REGEXP = ?"
		args = append(args, "^"+regexp.QuoteMeta(p.physical)+"$")
	} else if p.physical != "" {
		query += " SUBDIRECTORY ?"
		args = append(args, p.physical)
	}
	rows, err := v.db.QueryContext(ctx, query, args...)
	if err != nil {
		return volumeFailure(ctx)
	}
	defer rows.Close()
	for rows.Next() {
		var path string
		var size int64
		var location, modified any
		if err := rows.Scan(&path, &location, &size, &modified); err != nil || size < 0 {
			return volumeFailure(ctx)
		}
		if !strings.HasPrefix(path, p.physical) || exact && path != p.physical {
			continue
		}
		if err = visit(p.logicalPrefix+strings.TrimPrefix(path, p.physicalPrefix), size); err != nil {
			return err
		}
	}
	if rows.Err() != nil {
		return volumeFailure(ctx)
	}
	return ctx.Err()
}

func (v *clickVolume) size(ctx context.Context, key string) (int64, error) {
	p, err := v.resolve(key)
	if err != nil {
		return 0, err
	}
	size := int64(-1)
	err = v.entries(ctx, p, true, func(_ string, n int64) error {
		if size != -1 {
			return ErrKey
		}
		size = n
		return nil
	})
	if err != nil {
		return 0, err
	}
	if size < 0 {
		return 0, fs.ErrNotExist
	}
	return size, nil
}

func (v *clickVolume) list(ctx context.Context, prefix string, recursive bool, visit func([]string) error) error {
	p, err := v.resolve(prefix)
	if err != nil {
		return err
	}
	// With table mode's shared user volume the physical name does not
	// identify its category. A tools scan could otherwise delete keys or uploads.
	if v.kind == "table" && p.table == "" {
		return errors.ErrUnsupported
	}
	batch := make([]string, 0, 100)
	err = v.entries(ctx, p, false, func(name string, _ int64) error {
		if strings.HasSuffix(name, "/") || !recursive && strings.Contains(strings.TrimPrefix(name, prefix), "/") {
			return nil
		}
		batch = append(batch, name)
		if len(batch) == 100 {
			if err := visit(batch); err != nil {
				return err
			}
			batch = make([]string, 0, 100)
		}
		return ctx.Err()
	})
	if err != nil {
		return err
	}
	if len(batch) > 0 {
		return visit(batch)
	}
	return ctx.Err()
}

func (v *clickVolume) remove(ctx context.Context, key string) error {
	if _, err := v.size(ctx, key); err != nil {
		return err
	}
	p, err := v.resolve(key)
	if err != nil {
		return err
	}
	if _, err = v.db.ExecContext(ctx, "REMOVE "+p.clause+" FILE ?", p.physical); err != nil {
		return volumeFailure(ctx)
	}
	return nil
}

func (v *clickVolume) transfer(ctx context.Context, query, source, target string, size int64) error {
	rows, err := v.db.QueryContext(ctx, query, source, target)
	if err != nil {
		return volumeFailure(ctx)
	}
	defer rows.Close()
	var from, to, status string
	var fromBytes, toBytes int64
	if !rows.Next() || rows.Scan(&from, &to, &fromBytes, &toBytes, &status) != nil ||
		status != "SUCCEED" || fromBytes != size || toBytes != size || rows.Next() || rows.Err() != nil {
		return volumeFailure(ctx)
	}
	return nil
}

func (v *clickVolume) put(ctx context.Context, key string, src io.ReadSeeker, create bool) error {
	// Volume PUT unconditionally overwrites. Never use it for key provisioning
	// or any other operation that depends on exclusive creation.
	if create {
		return errors.ErrUnsupported
	}
	p, err := v.resolve(key)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp("", "dify-volume-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	n, err := io.Copy(tmp, checkedReader{ctx, src})
	closeErr := tmp.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if p.table != "" {
		_, err = v.db.ExecContext(ctx, "CREATE TABLE IF NOT EXISTS "+p.table+` (
 id INT PRIMARY KEY AUTO_INCREMENT,
 filename VARCHAR(255) NOT NULL,
 created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
 updated_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
 INDEX idx_filename (filename)
 ) WITH VOLUME`)
		if err != nil {
			return volumeFailure(ctx)
		}
	}
	return v.transfer(ctx, "PUT ? TO "+p.clause+" FILE ?", tmp.Name(), p.physical, n)
}

func (v *clickVolume) stream(ctx context.Context, key string) (io.ReadCloser, int64, error) {
	n, err := v.size(ctx, key)
	if err != nil {
		return nil, 0, err
	}
	p, err := v.resolve(key)
	if err != nil {
		return nil, 0, err
	}
	dir, err := os.MkdirTemp("", "dify-volume-*")
	if err != nil {
		return nil, 0, err
	}
	path := filepath.Join(dir, "object")
	if err = v.transfer(ctx, "GET "+p.clause+" FILE ? TO ?", p.physical, path, n); err != nil {
		os.RemoveAll(dir)
		return nil, 0, err
	}
	file, err := os.Open(path)
	if err != nil {
		os.RemoveAll(dir)
		return nil, 0, volumeFailure(ctx)
	}
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() != n {
		file.Close()
		os.RemoveAll(dir)
		return nil, 0, volumeFailure(ctx)
	}
	return &volumeReader{File: file, dir: dir}, n, nil
}

type volumeReader struct {
	*os.File
	dir string
}

func (r *volumeReader) Close() error { return errors.Join(r.File.Close(), os.RemoveAll(r.dir)) }
