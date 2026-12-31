# Legacy keyword extraction

The Go implementation runs offline. It reads a gzip-compressed copy of the word frequencies, IDF values and final segmentation model from Jieba 0.42.1 (MIT, see [the upstream notice](LICENSE.jieba)), plus the stopwords used by Dify 1.21.1. No Python interpreter or user dictionary is loaded in the serving process. The tables initialize once when keyword extraction is first used.

To rebuild the data and comparison cases from the pinned Dify source tree, run the following in the 1.21.1 `api/` directory with its locked environment installed.

```sh
PYTHONPATH=. .venv/bin/python -B ../go-api/internal/knowledge/keyword/testdata/export.py
cd ../go-api
go test -race ./internal/knowledge/keyword
```

The exporter is an offline test utility. It calls the same keyword handler as the original application. The reference handler returns an unordered set. The comparisons sort both outputs, and Go preserves term relevance order for new writes.

## Tencent sparse vectors

`testdata/tencent.py` records document and query weights from the 1.21.1
`tcvdb_text==1.1.2` Chinese model. The fixture includes only the frequencies
needed by the cases. To check the complete model, from the Go module run

```sh
./deploy/tencent-text/prepare.sh
DIFY_TEST_TENCENT_MODEL="$PWD/deploy/tencent-text" go test -count=1 -race ./internal/knowledge/keyword
```

For offline verification, pass the original installation's
`tcvdb_text/data` directory to `prepare.sh`. The script checks the pinned
SHA-256 digests before installing files. To refresh the small comparison
fixture, use the pinned API environment to run `testdata/tencent.py`.
The normal TF-IDF path still omits single-character tokens. Tencent uses
the full Jieba stream with its own stop words and case-sensitive hashes.

## Oracle Text

`testdata/oracle.py` exports Jieba 0.42.1 part-of-speech tags and Viterbi
parameters under the same MIT license as the dictionary. It retains only
the word classes used by the 1.21.1 Oracle driver. The English path filters
the alphanumeric entries in NLTK's English stopwords corpus after punctuation
removal. The reference package is `corpora/stopwords.zip` with SHA-256
`48c0e52d8b52546e827f53761fb30300c0ab94f70660d28bd65ba0a86270946b`.

To reproduce the data run `testdata/oracle.py` with the 1.21.1 environment
and both `punkt_tab` and `stopwords` available to NLTK. The comparison
fixture records the bound `CONTAINS` expression before Oracle evaluates it.
