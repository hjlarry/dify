package domain

// Datasource and tool installations share the plugin credential schema.
type Datasource ToolProvider

func (p Datasource) Schema(kind string) []any            { return ToolProvider(p).Schema(kind) }
func (p Datasource) Fields(kind string) ([]Field, error) { return ToolProvider(p).Fields(kind) }

const (
	DatasourceValidate = "validate_credentials"
	DocumentPages      = "get_online_document_pages"
	DocumentContent    = "get_online_document_page_content"
	WebsiteCrawl       = "get_website_crawl"
	DriveBrowse        = "online_drive_browse_files"
	DriveDownload      = "online_drive_download_file"
)

type DatasourceRequest struct {
	Dispatch
	Datasource string
	Operation  string
	Input      Object
}
