package adapter

import (
	"bytes"
	"context"
	"errors"
	"io"
	"mime/multipart"
	"net/url"
	"strconv"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/provider/domain"
)

type upload struct {
	name    string
	content []byte
	verify  bool
}

func (f upload) multipart() (io.Reader, string, error) {
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	part, err := w.CreateFormFile(f.name, f.name)
	if err != nil {
		return nil, "", err
	}
	if _, err = part.Write(f.content); err != nil {
		return nil, "", err
	}
	if err = w.WriteField("verify_signature", strconv.FormatBool(f.verify)); err != nil {
		return nil, "", err
	}
	if err = w.Close(); err != nil {
		return nil, "", err
	}
	return &buf, w.FormDataContentType(), nil
}

func paging(page, size int) url.Values {
	return url.Values{"page": {strconv.Itoa(page)}, "page_size": {strconv.Itoa(size)}}
}

func (c *Client) Plugins(ctx context.Context, tenant string, filter domain.PluginList) (domain.Plugins, error) {
	path := "management/list"
	query := paging(filter.Page, filter.Size)
	query.Set("response_type", "paged")
	if filter.Category != "" {
		if !domain.ValidCategory(filter.Category) {
			return domain.Plugins{}, domain.ErrInvalid
		}
		path = "management/" + filter.Category + "/list"
		query.Set("query", filter.Search)
		query.Set("language", filter.Language)
		query["tags"] = filter.Tags
	}
	var out domain.Plugins
	if err := c.unary(ctx, request{tenant: tenant, method: "GET", path: path, query: query}, &out); err != nil {
		return domain.Plugins{}, err
	}
	if err := checkTenant(tenant, out.List); err != nil {
		return domain.Plugins{}, err
	}
	return out, nil
}

func normalizePluginDeclaration(manifest domain.Object) {
	if manifest == nil {
		return
	}
	// A package may use a local offset. The console validates created_at as
	// a UTC timestamp, including when it fetches installations by ID.
	if stamp, ok := manifest["created_at"].(string); ok {
		if created, err := time.Parse(time.RFC3339Nano, stamp); err == nil {
			manifest["created_at"] = created.UTC().Format(time.RFC3339Nano)
		}
	}
	// Use the first populated capability in PluginDeclaration's precedence order.
	for _, key := range []string{"tool", "model", "datasource", "agent_strategy", "trigger"} {
		if capability, _ := manifest[key].(domain.Object); len(capability) > 0 {
			if key == "agent_strategy" {
				key = "agent-strategy"
			}
			manifest["category"] = key
			return
		}
	}
	manifest["category"] = "extension"
}

func checkTenant(tenant string, rows []domain.Object) error {
	if rows == nil {
		return domain.ErrProtocol
	}
	for _, row := range rows {
		if id, ok := row["tenant_id"]; ok && id != tenant {
			return domain.ErrProtocol
		}
		if declaration, ok := row["declaration"].(domain.Object); ok {
			normalizePluginDeclaration(declaration)
			if tool, ok := declaration["tool"].(domain.Object); ok {
				tool["plugin_id"] = row["plugin_id"]
			}
		}
	}
	return nil
}

func (c *Client) Installed(ctx context.Context, tenant, category string) ([]string, error) {
	var result struct {
		IDs []string `json:"plugin_ids"`
	}
	err := c.unary(ctx, request{tenant: tenant, method: "GET", path: "management/installation/ids", query: url.Values{"category": {category}}}, &result)
	return result.IDs, err
}
func (c *Client) ByPluginIDs(ctx context.Context, tenant string, ids []string) ([]domain.Object, error) {
	var out []domain.Object
	if err := c.unary(ctx, request{tenant: tenant, method: "POST", path: "management/installation/fetch/batch", data: domain.Object{"plugin_ids": ids}}, &out); err != nil {
		return nil, err
	}
	if err := checkTenant(tenant, out); err != nil {
		return nil, err
	}
	return out, nil
}
func (c *Client) Missing(ctx context.Context, tenant string, ids []string) ([]domain.Object, error) {
	var out []domain.Object
	err := c.unary(ctx, request{tenant: tenant, method: "POST", path: "management/installation/missing", data: domain.Object{"plugin_unique_identifiers": ids}}, &out)
	return out, err
}

func (c *Client) Manifest(ctx context.Context, tenant, id string) (domain.Object, error) {
	var out domain.Object
	err := c.unary(ctx, request{tenant: tenant, method: "GET", path: "management/fetch/manifest", query: url.Values{"plugin_unique_identifier": {id}}}, &out)
	normalizePluginDeclaration(out)
	return out, err
}
func (c *Client) DecodePackage(ctx context.Context, tenant, id string) (domain.Package, error) {
	var out domain.Package
	err := c.unary(ctx, request{tenant: tenant, method: "GET", path: "management/decode/from_identifier", query: url.Values{"plugin_unique_identifier": {id}}}, &out)
	normalizePluginDeclaration(out.Manifest)
	return out, err
}
func (c *Client) Upload(ctx context.Context, tenant string, data []byte, verify, bundle bool) (domain.Package, []domain.Object, error) {
	var pkg domain.Package
	var dependencies []domain.Object
	var out any = &pkg
	kind, name := "package", "dify_pkg"
	if bundle {
		kind, name, out = "bundle", "dify_bundle", &dependencies
	}
	err := c.unary(ctx, request{tenant: tenant, method: "POST", path: "management/install/upload/" + kind, data: upload{name, data, verify}}, out)
	normalizePluginDeclaration(pkg.Manifest)
	return pkg, dependencies, err
}

func (c *Client) Install(ctx context.Context, tenant string, in domain.InstallRequest) (domain.Object, error) {
	var out domain.Object
	err := c.unary(ctx, request{tenant: tenant, method: "POST", path: "management/install/identifiers", data: in}, &out)
	return out, err
}

func (c *Client) Upgrade(ctx context.Context, tenant, original string, in domain.InstallRequest) (domain.Object, error) {
	if len(in.IDs) != 1 || len(in.Metas) != 1 {
		return nil, domain.ErrInvalid
	}
	data := domain.Object{"original_plugin_unique_identifier": original, "new_plugin_unique_identifier": in.IDs[0], "source": in.Source, "meta": in.Metas[0]}
	var out domain.Object
	err := c.unary(ctx, request{tenant: tenant, method: "POST", path: "management/install/upgrade", data: data}, &out)
	return out, err
}

const tasksPath = "management/install/tasks"

func (c *Client) Tasks(ctx context.Context, tenant string, page, size int) ([]domain.Object, error) {
	var out []domain.Object
	err := c.unary(ctx, request{tenant: tenant, method: "GET", path: tasksPath, query: paging(page, size)}, &out)
	return out, err
}
func (c *Client) Task(ctx context.Context, tenant, id string) (domain.Object, error) {
	if uuid.Validate(id) != nil {
		return nil, domain.ErrInvalid
	}
	var out domain.Object
	err := c.unary(ctx, request{tenant: tenant, method: "GET", path: tasksPath + "/" + id}, &out)
	if err == nil {
		err = checkTenant(tenant, []domain.Object{out})
	}
	return out, err
}
func (c *Client) DeleteTask(ctx context.Context, tenant, id, identifier string) (bool, error) {
	path := tasksPath + "/delete_all"
	if id != "" {
		if uuid.Validate(id) != nil {
			return false, domain.ErrInvalid
		}
		path = tasksPath + "/" + id + "/delete"
		if identifier != "" {
			if !domain.ValidIdentifier(identifier) {
				return false, domain.ErrInvalid
			}
			path += "/" + identifier
		}
	}
	var out bool
	err := c.unary(ctx, request{tenant: tenant, method: "POST", path: path}, &out)
	return out, err
}

func (c *Client) Uninstall(ctx context.Context, tenant, installation string) (bool, error) {
	if uuid.Validate(installation) != nil {
		return false, domain.ErrInvalid
	}
	var ok bool
	err := c.unary(ctx, request{tenant: tenant, method: "POST", path: "management/uninstall", data: domain.Object{"plugin_installation_id": installation}}, &ok)
	return ok, err
}

func (c *Client) DebuggingKey(ctx context.Context, tenant string) (string, error) {
	var out struct {
		Key string `json:"key"`
	}
	err := c.unary(ctx, request{tenant: tenant, method: "POST", path: "debugging/key"}, &out)
	if err == nil && out.Key == "" {
		return "", domain.ErrProtocol
	}
	return out.Key, err
}

func (c *Client) Readme(ctx context.Context, tenant, identifier, language string) (string, error) {
	var out struct {
		Content *string `json:"content"`
	}
	q := url.Values{"tenant_id": {tenant}, "plugin_unique_identifier": {identifier}, "language": {language}}
	err := c.unary(ctx, request{tenant: tenant, method: "GET", path: "management/fetch/readme", query: q}, &out)
	var pe *domain.PluginError
	if errors.As(err, &pe) && pe.Status == 404 {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if out.Content == nil {
		return "", domain.ErrProtocol
	}
	return *out.Content, nil
}
