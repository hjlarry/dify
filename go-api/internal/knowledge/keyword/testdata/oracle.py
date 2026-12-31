"""Prepare the 1.21.1 Oracle Text query model and pinned comparisons."""

import gzip
import json
import re
from pathlib import Path

import jieba.posseg as pos
import nltk
from nltk.corpus import stopwords

ROOT = Path(__file__).resolve().parent
KEEP = {"nr", "Ng", "eng", "nz", "n", "ORG", "v"}
STOP = set(stopwords.words("english"))
states = sorted(pos.trans_P)
ids = {state: i for i, state in enumerate(states)}


def export():
    incoming = [{} for _ in states]
    for old, targets in pos.trans_P.items():
        for new, weight in targets.items():
            incoming[ids[new]][ids[old]] = weight
    model = {
        "words": {
            word: True for word, tag in pos.dt.word_tag_tab.items() if tag in KEEP
        },
        "allowed": {
            ch: [ids[state] for state in choices]
            for ch, choices in pos.char_state_tab_P.items()
        },
        "states": [
            {
                "span": state[0],
                "keep": state[1] in KEEP,
                "start": pos.start_P[state],
                "incoming": incoming[ids[state]],
                "emission": pos.emit_P[state],
            }
            for state in states
        ],
        "stop": {word: True for word in STOP if word.isalnum()},
    }
    with gzip.GzipFile(
        ROOT.parent / "oracle-pos.gz", "wb", compresslevel=9, mtime=0
    ) as f:
        f.write(
            json.dumps(
                model, ensure_ascii=False, sort_keys=True, separators=(",", ":")
            ).encode()
        )


def expected(text):
    if not re.search(r"[\u4e00-\u9fa5]", text):
        words = nltk.word_tokenize(re.sub(r"[^\w ]", "", text))
        return " ACCUM ".join(w for w in words if w not in STOP)
    result = []
    current = ""
    for word, tag in pos.cut(text):
        if tag in KEEP:
            current += word
        elif current:
            result.append(current)
            current = ""
    if current:
        result.append(current)
    return " ACCUM ".join(result)


if __name__ == "__main__":
    export()
    texts = [
        "南京市长江大桥，研究生命起源。",
        "我爱北京天安门！阿里巴巴、腾讯云和甲骨文",
        "工作流和知识库，有哪些 API？",
        "API/FAQ 你好世界！Dify.ai v1.21.1 OpenAPI 2026",
        "Dify workflow and Knowledge Base",
        "a and the This is A testing tool.",
        "gonna wanna cannot gotta gimme lemme",
        "What's new? 用户自建插件 MCP OAuth token",
        "C# and C++ use-v1.21! log_id#3\n1",
        "the and is",
        "",
        "超弦图谱量子化 翰璋璇尧 自研繁體詞彙",
        "知识库、切分、向量。词性标注，过滤停用词。",
        "马化腾出生于广东省汕头市潮南区，曾就读深圳大学。",
    ]
    (ROOT / "oracle.json").write_text(
        json.dumps(
            {text: expected(text) for text in texts},
            ensure_ascii=False,
            indent=2,
            sort_keys=True,
        )
        + "\n",
        encoding="utf-8",
    )
