package domain

// SpaceFileQuery describes account reads of the external virtual filesystem.
// Neither the HTTP endpoint nor the backing space comes from the request.
type SpaceFileQuery struct {
	Command, Path, OldPath, NewPath, Mode, Consistency                   string
	Cursor, Text, MetadataKey, MetadataValue, NameContains, ResourceType string
	Limit, Depth, TimeoutMS                                              int
	Semantic                                                             bool
}

var fileOperations = map[string]string{
	"ls": "listKnowledgeFs", "tree": "treeKnowledgeFs", "grep": "grepKnowledgeFs",
	"find": "findKnowledgeFs", "cat": "catKnowledgeFs", "stat": "statKnowledgeFs", "diff": "diffKnowledgeFs",
}

func FileOperation(command string) string { return fileOperations[command] }

// SpaceRejection preserves upstream status without exposing the response body.
type SpaceRejection int

func (SpaceRejection) Error() string { return "KnowledgeFS rejected the request" }

func ProductRejection(status int, _ Object) error {
	switch status {
	case 400, 403, 404, 409, 413, 422, 429, 503, 504:
		return SpaceRejection(status)
	}
	return ErrRetrieval
}
