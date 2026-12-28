"""Rebuild the offline lexical data and comparison examples from the pinned API environment."""

import gzip
import json
from pathlib import Path

import jieba
from jieba import finalseg

from core.rag.datasource.keyword.jieba.jieba_keyword_table_handler import JiebaKeywordTableHandler
from core.rag.datasource.keyword.jieba.stopwords import STOPWORDS

target = Path(__file__).resolve().parent.parent
assert jieba.__version__ == "0.42.1"
handler = JiebaKeywordTableHandler()
jieba.initialize()
states = "BEMS"


def model():
    yield f"{jieba.dt.total} {handler._tfidf.median_idf}\n"
    for key, freq in sorted(jieba.dt.FREQ.items()):
        if freq:
            yield f"{key} {freq}\n"
    yield "\n"
    for key, idf in sorted(handler._tfidf.idf_freq.items()):
        yield f"{key} {idf}\n"
    yield "\n"
    params = {
        "initial": [finalseg.start_P[x] for x in states],
        "transition": [[finalseg.trans_P[x].get(y, 0) for y in states] for x in states],
        "emission": [finalseg.emit_P[x] for x in states],
        "stop": sorted(STOPWORDS),
    }
    yield json.dumps(params, ensure_ascii=False, sort_keys=True, separators=(",", ":"))


with (target / "jieba.gz").open("wb") as out:
    with gzip.GzipFile(fileobj=out, mode="wb", compresslevel=7, mtime=0, filename="") as data:
        for line in model():
            data.write(line.encode())

texts = [
    "上海自贸区跨境电商税收政策有哪些？",
    "Dify 中文分段 知识库 workflow 1.21.1 API & tools",
    "Graphon workflow status and retry with a timeout",
    "MySQL, Go, gRPC & Rust, distributed systems. GraphQL GraphQL.",
    "中文混排，南京市长江大桥，研究生命起源。",
    "银行转账和网上支付功能，两步验证！",
    "小明硕士毕业于中国科学院计算所，后在日本京都大学深造",
    "foobar@example.com S3-compatible; open_source code, C++ 15.5%",
    "nlp 与机器学习；GPU 大语言模型如何运行?",
    "Amazon AWS cloud storage and shipping fees return policy new policy",
    "白日依山尽 黄河入海流 欲穷千里目 更上一层楼",
    "stopwords the it a an 1 牛 x 中文词典",
    "测试🚀 跨度123.4% foo-bar@example.com，返回文件：/files/image-preview",
    "陌生新词和未登录词，靓仔把我撞倒，杭研大厦。",
    "other 知识总结/奇妙文档; 一个高效、可靠的本地索引系统。",
]
examples = [
    dict(text=text, limit=k, want=sorted(handler.extract_keywords(text, k)))
    for text in texts for k in (1, 4, 10)
]
(target / "testdata" / "examples.json").write_text(json.dumps(examples, ensure_ascii=False, indent=2) + "\n")
