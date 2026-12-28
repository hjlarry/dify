#!/usr/bin/env python3
"""Mechanical DDD architecture, forbidden-scope, and anti-stub checker for go-api.

Runs cleanly with Python stdlib only (no external packages required).
"""
from __future__ import annotations

import re
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
MODULE = "github.com/langgenius/dify/go-api"

DOMAIN_FORBIDDEN_IMPORTS = (
    "net/http",
    "database/sql",
    "github.com/jackc/pgx",
    "google.golang.org/grpc",
    f"{MODULE}/internal/repo",
)

PLATFORM_FORBIDDEN_PREFIXES = (
    f"{MODULE}/internal/identity",
    f"{MODULE}/internal/app",
    f"{MODULE}/internal/workflow",
    f"{MODULE}/internal/conversation",
    f"{MODULE}/internal/provider",
    f"{MODULE}/internal/knowledge",
    f"{MODULE}/internal/trigger",
)

# Forbidden routes/tables/identifiers synced with spec/FORBIDDEN_SCOPE.yaml
FORBIDDEN_LITERALS = [
    "/api-based-extension",
    "api_based_extensions",
    "ApiBasedExtension",
    "/annotation-reply",
    "app_annotation_settings",
    "message_annotations",
    "app_annotation_hit_histories",
    "/rag/pipelines",
    "document_pipeline_execution_logs",
    "/more-like-this",
    "MoreLikeThis",
    "/audio-to-text",
    "/text-to-audio",
    "/installed-apps",
    "installed_apps",
    "/trial-apps",
    "account_trial_app_records",
    "/api/login",
    "/api/email-code-login",
    "/api/saved-messages",
    "account_webapps",
    "AppModeChannel",
    "load_balancing_model_configs",
    "/human-input/v2",
    "human_input_im_channels",
    "/file-scan",
    "/workflow/comments",
    "workflow_comments",
    "evaluation_runs",
    "/external-agents",
    "external_agent_invocations",
]

STUB_PATTERNS = [
    (re.compile(r"\b(TODO|FIXME)\b"), "TODO/FIXME placeholder found"),
    (re.compile(r'panic\s*\(\s*"[^"]*not implemented[^"]*"\s*\)', re.I), "panic not implemented stub"),
    (re.compile(r"\bt\.Skip(?:f|Now)?\s*\("), "skipped test (t.Skip) forbidden in overnight slices"),
]


def parse_go_imports(text: str) -> list[str]:
    imports: list[str] = []
    for m in re.finditer(r'import\s+"([^"]+)"', text):
        imports.append(m.group(1))
    for block in re.finditer(r"import\s*\((.*?)\)", text, flags=re.S):
        for m in re.finditer(r'"([^"]+)"', block.group(1)):
            imports.append(m.group(1))
    return imports


def main() -> int:
    errors: list[str] = []
    go_files = sorted(list((ROOT / "cmd").rglob("*.go")) + list((ROOT / "internal").rglob("*.go")))

    for path in go_files:
        rel = path.relative_to(ROOT).as_posix()
        text = path.read_text(encoding="utf-8", errors="ignore")
        imports = parse_go_imports(text)

        # 1. Domain layer purity
        if "/domain/" in rel and not rel.endswith("_test.go"):
            for imp in imports:
                if any(imp == f or imp.startswith(f + "/") for f in DOMAIN_FORBIDDEN_IMPORTS):
                    errors.append(f"[DDD:domain-purity] {rel} imports forbidden package {imp!r}")
                if re.search(r"/internal/[^/]+/(repo|transport|adapter)(/|$)", imp):
                    errors.append(f"[DDD:domain-purity] {rel} imports infra package {imp!r}")

        # 2. Platform independence
        if rel.startswith("internal/platform/"):
            for imp in imports:
                if any(imp == p or imp.startswith(p + "/") for p in PLATFORM_FORBIDDEN_PREFIXES):
                    errors.append(f"[DDD:platform-isolation] {rel} imports business context {imp!r}")

        # 3. Cross-context repo/transport encapsulation
        m_ctx = re.match(r"^internal/([^/]+)/", rel)
        if m_ctx and m_ctx.group(1) not in ("platform", "repo", "commercial"):
            own_ctx = m_ctx.group(1)
            for imp in imports:
                m_imp = re.match(rf"^{re.escape(MODULE)}/internal/([^/]+)/(repo|transport)(/|$)", imp)
                if m_imp and m_imp.group(1) != own_ctx:
                    errors.append(
                        f"[DDD:cross-context] {rel} ({own_ctx}) must not import {m_imp.group(1)}/{m_imp.group(2)}; use domain/usecase ports"
                    )

        # 4. Forbidden scope check
        for lit in FORBIDDEN_LITERALS:
            if lit in text:
                errors.append(f"[FORBIDDEN_SCOPE] {rel} references forbidden symbol/route/table {lit!r}")

        # 5. Anti-stub check
        for pat, desc in STUB_PATTERNS:
            if pat.search(text):
                errors.append(f"[ANTI_STUB] {rel}: {desc}")

    if errors:
        print(f"Architecture / scope gate FAILED ({len(errors)} violations):")
        for e in errors:
            print("  -", e)
        return 1

    print(f"Architecture, DDD boundary, forbidden-scope & anti-stub gate PASSED ({len(go_files)} Go files checked).")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
