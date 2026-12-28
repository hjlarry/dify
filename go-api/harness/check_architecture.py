#!/usr/bin/env python3
"""Check Go architecture, forbidden scope and placeholders."""

from __future__ import annotations

import re
from pathlib import Path

import yaml

ROOT = Path(__file__).resolve().parents[1]
MODULE = "github.com/langgenius/dify/go-api"

DOMAIN_FORBIDDEN_IMPORTS = (
    "net/http",
    "database/sql",
    "github.com/jackc/pgx",
    "google.golang.org/grpc",
    f"{MODULE}/internal/repo",
)
ENGINE_FORBIDDEN_IMPORTS = (*DOMAIN_FORBIDDEN_IMPORTS, "github.com/redis/go-redis", "github.com/go-redis/redis")

# Match quoted strings and runes before interpreting comment delimiters inside them.
GO_STRING = r'"(?:\\.|[^"\\])*"|`[^`]*`'
GO_TOKEN = re.compile(rf"""({GO_STRING}|'(?:\\.|[^'\\])*')|//[^\n]*|/\*.*?\*/""", re.DOTALL)
GO_IMPORT = re.compile(rf"^\s*import\s*(\([^)]*\)|(?:[\w.]+\s*)?(?:{GO_STRING}))", re.MULTILINE)
ROUTE = re.compile(r"(?:[A-Z]+[ \t]+)?(/[^\s?#]*)(?:[?#].*)?")
TABLE = re.compile(
    r'\b(?:from|join|into|update|table|truncate|using)\s+(?:only\s+)?(?:"?\w+"?\s*\.\s*)?"?(\w+)',
    re.IGNORECASE,
)

STUB_PATTERNS = [
    (re.compile(r"\b(TODO|FIXME)\b"), "TODO/FIXME placeholder found"),
    (
        re.compile(r'panic\s*\(\s*["`][^"`]*not implemented[^"`]*["`]\s*\)', re.IGNORECASE),
        "panic not implemented stub",
    ),
    (
        re.compile(r"\bt\.Skip(?:f|Now)?\s*\("),
        "skipped test (t.Skip) forbidden in overnight slices",
    ),
]


def load_scope(path: Path) -> dict[str, set[str]]:
    spec = yaml.safe_load(path.read_text(encoding="utf-8"))
    if spec.pop("version") != 1 or spec.pop("policy") != "fail_on_match":
        raise ValueError(f"Unsupported scope policy in {path}")
    rules = {
        "forbidden_routes": set(),
        "forbidden_tables": set(),
        "forbidden_identifiers": set(),
    }
    for group in spec.values():
        for feature in group:
            for key, values in rules.items():
                values.update(feature.get(key, ()))
    return rules


def check_imports(rel: str, code: str) -> list[str]:
    errors = []
    own = rel.split("/")[1] if rel.startswith("internal/") else None
    domain = "/domain/" in rel and not rel.endswith("_test.go")
    engine = rel.startswith("internal/workflow/engine/") and not rel.endswith("_test.go")
    for block in GO_IMPORT.findall(code):
        for literal in re.findall(GO_STRING, block):
            imp = literal[1:-1]
            local = re.match(rf"^{re.escape(MODULE)}/internal/([^/]+)(?:/([^/]+))?", imp)
            target, layer = local.groups() if local else (None, None)
            infrastructure = layer in ("repo", "transport", "adapter")
            if engine and (
                (imp.startswith(MODULE + "/") and (target, layer) != ("workflow", "engine"))
                or any(imp == pkg or imp.startswith(pkg + "/") for pkg in ENGINE_FORBIDDEN_IMPORTS)
            ):
                errors.append(f"[Graphon:engine-isolation] {rel} imports host or infrastructure package {imp!r}")
            if domain and (
                infrastructure or any(imp == pkg or imp.startswith(pkg + "/") for pkg in DOMAIN_FORBIDDEN_IMPORTS)
            ):
                errors.append(f"[DDD:domain-purity] {rel} imports forbidden package {imp!r}")
            if own == "platform" and target and target != "platform":
                errors.append(f"[DDD:platform-isolation] {rel} imports {imp!r}")
            if own not in (None, "platform", "repo") and target != own and infrastructure:
                errors.append(f"[DDD:cross-context] {rel} imports {imp!r}; use domain/usecase ports")
    return errors


def check_file(rel: str, text: str, rules: dict[str, set[str]]) -> list[str]:
    errors = []
    matches = set()
    if rel.endswith(".sql"):
        code = re.sub(r"--[^\n]*|/\*.*?\*/", " ", text, flags=re.DOTALL)
        values = [code]
    else:
        code = GO_TOKEN.sub(lambda m: m[1] or " ", text)
        errors.extend(check_imports(rel, code))
        if re.search(r"\bfunc\s+Test\w+\s*\([^)]*\)\s*\{\s*\}", code):
            errors.append(f"[ANTI_STUB] {rel}: empty Go test")
        if re.search(r"\bfunc\b[^{;]*\([^)]*\bResponseWriter\b[^)]*\)\s*\{\s*\}", code):
            errors.append(f"[ANTI_STUB] {rel}: empty HTTP handler")
        for pat, desc in STUB_PATTERNS:
            if pat.search(text):
                errors.append(f"[ANTI_STUB] {rel}: {desc}")
        values = [literal[1:-1] for literal in re.findall(GO_STRING, code)]
        for value in values:
            route = ROUTE.fullmatch(value)
            if not route:
                continue
            path = route[1] + "/"
            for rule in rules["forbidden_routes"]:
                # WebApp /api/... rules are rooted. Other routes can have different API prefixes.
                index = path.find(rule + "/")
                if index == 0 or (index > 0 and not rule.startswith("/api/")):
                    matches.add(rule)

    for value in values:
        matches.update(name.lower() for name in TABLE.findall(value) if name.lower() in rules["forbidden_tables"])

    # sqlc mirrors unused legacy fields such as more_like_this. Keep checking the source
    # queries and generated table references, even when the model identifiers are exempt.
    generated = (
        rel.startswith("internal/repo/sqlc/")
        and rel.endswith(".go")
        and text.startswith("// Code generated by sqlc. DO NOT EDIT.")
    )
    if not generated:
        matches.update(name for name in rules["forbidden_identifiers"] if name in code)
    for name in sorted(matches):
        errors.append(f"[FORBIDDEN_SCOPE] {rel} references forbidden symbol/route/table {name!r}")
    return errors


def main() -> int:
    rules = load_scope(ROOT / "spec/FORBIDDEN_SCOPE.yaml")
    files = sorted(
        p for folder in ("cmd", "internal") for p in (ROOT / folder).rglob("*") if p.suffix in (".go", ".sql")
    )
    errors = []
    for path in files:
        errors.extend(
            check_file(
                path.relative_to(ROOT).as_posix(),
                path.read_text(encoding="utf-8"),
                rules,
            )
        )
    if errors:
        print(f"Architecture / scope gate FAILED ({len(errors)} violations):")
        for e in errors:
            print("  -", e)
        return 1

    print(f"Architecture, DDD boundary, forbidden-scope & anti-stub gate PASSED ({len(files)} files checked).")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
