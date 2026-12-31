"""Generate compact comparisons from Dify 1.21.1's tcvdb_text 1.1.2."""

import json
from pathlib import Path

from tcvdb_text.encoder import BM25Encoder

examples = [
    "Dify Dify v1.21.1 is an AI workflow, and 42%",
    "研究生命起源。南京市长江大桥",
    "知识库的工作流，工作流 API，Go 语言",
    "A+B C++ go-api.com /api/v1 File_name",
    "测试🚀。2026年12月31日 3.14% ￥29",
    "the a 的\n\t中 我爱北京天安门\r\n日本語",
    "x yz 🐱 中文标点！汉字、一二三四。",
    "葡萄牙语 São Paulo – Crème brûlée",
    "e-mail@example.com, abc123-AB+17, 100%%",
    "乒乓球拍卖完了 研究生毕业于中国科学院计算所",
    "the and if",
    "",
]

m = BM25Encoder.default("zh")
cases = []
for text in examples:
    docs = m.encode_texts(text)
    queries = m.encode_queries(text)
    cases.append({"text": text, "document": docs, "query": queries})
freq = {
    str(i): m.token_freq[str(i)]
    for c in cases
    for i, _ in c["document"]
    if str(i) in m.token_freq
}
Path(__file__).with_suffix(".json").write_text(
    json.dumps(
        {
            "stop": sorted(
                {
                    w
                    for s in examples
                    for w in m.tokenizer.cut(s)
                    if m.tokenizer._is_stop_word(w)
                }
            ),
            "params": {
                "b": m.b,
                "k1": m.k1,
                "doc_count": m.doc_count,
                "average_doc_length": m.average_doc_length,
                "token_freq": freq,
            },
            "cases": cases,
        },
        ensure_ascii=False,
        sort_keys=True,
        indent=2,
    )
    + "\n",
    encoding="utf-8",
)
