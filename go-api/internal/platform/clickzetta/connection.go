// Package clickzetta opens SQL connections for native tables and volumes.
package clickzetta

import (
	"database/sql"
	"errors"
	"net/url"
	"strings"
	"time"

	cz "github.com/clickzetta/goclickzetta"
)

type Config struct {
	UserName, Password, Instance               string
	Workspace, VirtualCluster, Schema, Service string
}

func (c Config) Open() (*sql.DB, error) {
	if !strings.Contains(c.Service, "://") {
		c.Service = "https://" + c.Service
	}
	u, err := url.Parse(c.Service)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || c.UserName == "" || c.Password == "" || c.Instance == "" {
		return nil, errors.New("invalid ClickZetta credentials or service")
	}
	local := u.Scheme == "http" && (u.Hostname() == "127.0.0.1" || u.Hostname() == "localhost" || u.Hostname() == "::1")
	if u.Scheme != "https" && !local {
		return nil, errors.New("ClickZetta service requires HTTPS")
	}
	cfg := cz.Config{UserName: c.UserName, Password: c.Password, Instance: c.Instance, Workspace: c.Workspace, VirtualCluster: c.VirtualCluster, Schema: c.Schema, Service: strings.TrimRight(c.Service, "/"), Protocol: u.Scheme, Params: map[string]*string{}}
	db := sql.OpenDB(cz.NewConnector(cz.ClickzettaDriver{}, cfg))
	db.SetMaxOpenConns(8)
	db.SetConnMaxIdleTime(5 * time.Minute)
	return db, nil
}
