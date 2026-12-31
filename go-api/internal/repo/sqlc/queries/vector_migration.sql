-- name: QdrantIndexCollections :many
SELECT collection_name FROM dataset_collection_bindings ORDER BY id;
