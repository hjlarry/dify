"""Repackage the static assets from the locked Flask-RESTX distribution unchanged."""
from importlib.metadata import distribution
from pathlib import Path
from zipfile import ZIP_DEFLATED, ZipFile, ZipInfo


def main() -> None:
    release = distribution("flask-restx")
    if "e44a2861b854" not in (release.read_text("direct_url.json") or ""):
        raise SystemExit("Use the locked RESTX revision from the 1.21.1 API environment")
    root = release.locate_file("flask_restx/static")
    dest = Path(__file__).resolve().parents[2] / "platform/httpserver/apidocs"
    with ZipFile(dest / "swaggerui.zip", "w") as assets:
        for path in sorted(root.rglob("*")):
            if path.is_file():
                entry = ZipInfo(path.relative_to(root).as_posix())
                entry.create_system = 3
                entry.external_attr = 0o100644 << 16
                assets.writestr(entry, path.read_bytes(), compress_type=ZIP_DEFLATED, compresslevel=9)
    (dest / "LICENSE.restx").write_text(release.read_text("licenses/LICENSE"))


if __name__ == "__main__":
    main()
