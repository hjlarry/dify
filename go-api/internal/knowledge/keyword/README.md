# Legacy keyword extraction

The Go implementation runs offline. It reads a gzip-compressed copy of the word frequencies, IDF values and final segmentation model from Jieba 0.42.1 (MIT, see [the upstream notice](LICENSE.jieba)), plus the stopwords used by Dify 1.21.1. No Python interpreter or user dictionary is loaded in the serving process. The tables initialize once when keyword extraction is first used.

To rebuild the data and comparison cases from the pinned Dify source tree, run the following in the 1.21.1 `api/` directory with its locked environment installed.

```sh
PYTHONPATH=. .venv/bin/python -B ../go-api/internal/knowledge/keyword/testdata/export.py
cd ../go-api
go test -race ./internal/knowledge/keyword
```

The exporter is an offline test utility. It calls the same keyword handler as the original application. The reference handler returns an unordered set. The comparisons sort both outputs, and Go preserves term relevance order for new writes.
