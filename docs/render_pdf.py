from __future__ import annotations

import argparse
import os
from pathlib import Path
import subprocess
import tempfile

import fitz
import markdown


DOCS = Path(__file__).resolve().parent
SOURCE = DOCS / "model-surge-transformer-design.md"
HTML = DOCS / "model-surge-transformer-design.html"
PDF = DOCS / "model-surge-transformer-design.pdf"
EDGE = Path(r"C:\Program Files (x86)\Microsoft\Edge\Application\msedge.exe")

CSS = r"""
:root {
  --ink: #172521;
  --muted: #5b6b66;
  --primary: #147a57;
  --primary-soft: #e9f5ef;
  --secondary: #2e67a3;
  --secondary-soft: #edf4fb;
  --accent: #b7791f;
  --accent-soft: #fff7e6;
  --danger: #b34444;
  --line: #d8e2de;
  --paper: #ffffff;
}
* { box-sizing: border-box; }
html { font-size: 10.5pt; }
body {
  margin: 0 auto;
  max-width: 178mm;
  color: var(--ink);
  background: var(--paper);
  font-family: "Microsoft YaHei", "Noto Sans CJK SC", "Source Han Sans SC", Arial, sans-serif;
  font-size: 10.5pt;
  line-height: 1.72;
  letter-spacing: 0.01em;
}
@page { size: A4; margin: 18mm 16mm 19mm 16mm; }
.cover {
  min-height: 242mm;
  padding: 23mm 12mm 15mm;
  display: flex;
  flex-direction: column;
  position: relative;
  overflow: hidden;
  color: #12372d;
  background: linear-gradient(145deg, #f5fbf8 0%, #e7f4ee 62%, #edf4fb 100%);
  border: 1px solid #cfe3d9;
  break-after: page;
}
.cover:before {
  content: "";
  position: absolute;
  width: 86mm;
  height: 86mm;
  right: -26mm;
  top: -24mm;
  border-radius: 50%;
  background: rgba(20, 122, 87, 0.12);
  box-shadow: -44mm 34mm 0 rgba(46, 103, 163, 0.08);
}
.cover .eyebrow { color: var(--primary); font-weight: 700; letter-spacing: 0.18em; font-size: 9pt; }
.cover h1 { font-size: 29pt; line-height: 1.28; margin: 29mm 0 7mm; border: 0; color: #103f31; padding: 0; break-before: auto; }
.cover .subtitle { font-size: 14pt; color: #365f53; line-height: 1.6; max-width: 135mm; }
.cover .decision { margin-top: 19mm; padding: 6mm; border-left: 4px solid var(--primary); background: rgba(255,255,255,.72); font-size: 11.5pt; }
.cover .meta { margin-top: auto; display: grid; grid-template-columns: 1fr 1fr; gap: 3mm 10mm; font-size: 9.5pt; color: #48675e; }
.cover .meta strong { display: block; color: #173e33; font-size: 10.5pt; }
h1, h2, h3 { line-height: 1.38; break-after: avoid; color: #173e33; }
h1 { font-size: 20pt; margin: 0 0 7mm; padding-bottom: 3mm; border-bottom: 2px solid var(--primary); break-before: page; }
h2 { font-size: 14pt; margin: 8mm 0 3mm; padding-left: 3mm; border-left: 3px solid var(--secondary); }
h3 { font-size: 11.5pt; margin: 5mm 0 2mm; color: #245f4a; }
p { margin: 0 0 3.2mm; orphans: 3; widows: 3; }
ul, ol { margin: 1.5mm 0 3.5mm; padding-left: 6mm; }
li { margin: 0 0 1.2mm; }
strong { color: #103f31; }
a { color: var(--secondary); text-decoration: none; overflow-wrap: anywhere; }
code {
  font-family: "Cascadia Code", Consolas, monospace;
  font-size: 8.6pt;
  color: #194d3d;
  background: #f0f6f3;
  border-radius: 3px;
  padding: 0.2mm 0.8mm;
  overflow-wrap: anywhere;
}
pre {
  margin: 3mm 0 4mm;
  padding: 4mm;
  border: 1px solid #d6e4de;
  border-left: 3px solid var(--primary);
  border-radius: 4px;
  background: #f6faf8;
  white-space: pre-wrap;
  overflow-wrap: anywhere;
  break-inside: auto;
}
pre code { padding: 0; background: transparent; color: #203b33; font-size: 8.2pt; line-height: 1.55; }
table { width: 100%; border-collapse: collapse; margin: 3mm 0 5mm; font-size: 8.6pt; line-height: 1.48; }
thead { display: table-header-group; }
tr { break-inside: avoid; }
th { background: #e8f3ee; color: #173e33; font-weight: 700; text-align: left; }
th, td { border: 1px solid var(--line); padding: 2.1mm 2.3mm; vertical-align: top; overflow-wrap: anywhere; }
tbody tr:nth-child(even) { background: #fafcfb; }
blockquote {
  margin: 4mm 0;
  padding: 3.5mm 4mm;
  border-left: 4px solid var(--accent);
  background: var(--accent-soft);
  color: #5e4a24;
  break-inside: avoid;
}
blockquote p:last-child { margin-bottom: 0; }
hr { border: 0; border-top: 1px solid var(--line); margin: 7mm 0; }
img { display: block; max-width: 100%; max-height: 205mm; object-fit: contain; margin: 3mm auto 2mm; break-inside: avoid; }
.figure { break-inside: avoid; margin: 4mm 0 6mm; }
.figure img { border: 1px solid #e0e8e4; background: white; padding: 2mm; }
.caption { text-align: center; color: var(--muted); font-size: 8.5pt; margin-top: 1mm; }
.toc { break-after: page; font-size: 9.8pt; line-height: 1.55; }
.toc ul { list-style: none; padding-left: 0; }
.toc ul ul { padding-left: 5mm; }
.toc li { margin: 0.7mm 0; }
.toc a { color: #284a40; }
/* 最后一个追踪表略微收紧，避免只留下一段孤立尾页。 */
h2:last-of-type + table { margin-bottom: 2mm; font-size: 8.2pt; line-height: 1.38; }
h2:last-of-type + table th,
h2:last-of-type + table td { padding: 1.5mm 1.9mm; }
.badge { display: inline-block; padding: 0.2mm 1.6mm; border-radius: 10px; font-size: 8pt; font-weight: 700; }
.badge-fact { background: var(--primary-soft); color: var(--primary); }
.badge-design { background: var(--secondary-soft); color: var(--secondary); }
.badge-risk { background: #fbeaea; color: var(--danger); }
.evidence { font-size: 8.6pt; color: #4e625c; }
.small { font-size: 8.6pt; color: var(--muted); }
.keep { break-inside: avoid; }
.no-break-before { break-before: auto !important; }
.footer-note { margin-top: 8mm; padding-top: 3mm; border-top: 1px solid var(--line); color: var(--muted); font-size: 8.5pt; }
"""


def build_html() -> None:
    text = SOURCE.read_text(encoding="utf-8")
    md = markdown.Markdown(
        extensions=["extra", "toc", "sane_lists"],
        extension_configs={"toc": {"title": "目录", "toc_depth": "1-3", "permalink": False}},
        output_format="html5",
    )
    body = md.convert(text)
    html = (
        "<!doctype html><html lang=\"zh-CN\"><head><meta charset=\"utf-8\">"
        "<meta name=\"viewport\" content=\"width=device-width,initial-scale=1\">"
        "<title>model-surge-transformer 详细设计</title>"
        f"<style>{CSS}</style></head><body>{body}</body></html>"
    )
    HTML.write_text(html, encoding="utf-8")


def print_pdf() -> None:
    if not EDGE.exists():
        raise RuntimeError(f"Edge not found: {EDGE}")
    with tempfile.TemporaryDirectory(prefix="transformer-pdf-", dir=DOCS / "verification") as td:
        raw = Path(td) / "raw.pdf"
        profile = Path(td) / "profile"
        cmd = [
            str(EDGE),
            "--headless=new",
            "--disable-gpu",
            "--disable-extensions",
            "--no-pdf-header-footer",
            f"--user-data-dir={profile}",
            f"--print-to-pdf={raw}",
            HTML.as_uri(),
        ]
        env = os.environ.copy()
        completed = subprocess.run(cmd, capture_output=True, text=True, encoding="utf-8", errors="replace", env=env)
        if completed.returncode != 0:
            raise RuntimeError(f"Edge print failed ({completed.returncode}): {completed.stdout}\n{completed.stderr}")
        if not raw.exists() or raw.stat().st_size == 0:
            raise RuntimeError(f"Edge did not create PDF: {completed.stdout}\n{completed.stderr}")

        doc = fitz.open(raw)
        total = len(doc)
        for index, page in enumerate(doc):
            width, height = page.rect.width, page.rect.height
            y = height - 17
            page.draw_line((45, y - 7), (width - 45, y - 7), color=(0.78, 0.84, 0.81), width=0.5)
            page.insert_text((45, y + 3), "MODEL SURGE TRANSFORMER  /  DESIGN", fontsize=6.7, color=(0.35, 0.43, 0.40))
            label = f"{index + 1} / {total}"
            label_width = fitz.get_text_length(label, fontsize=7)
            page.insert_text((width - 45 - label_width, y + 3), label, fontsize=7, color=(0.35, 0.43, 0.40))
        doc.set_metadata({
            "title": "model-surge-transformer 详细设计",
            "author": "ModelSurge",
            "subject": "Canonical IR、协议编解码、流式状态机与迁移设计",
            "keywords": "ModelSurge, Transformer, Canonical IR, Anthropic, OpenAI, Gemini, SSE",
        })
        doc.save(PDF, garbage=4, deflate=True)
        doc.close()
        print(f"generated {PDF} ({total} pages)")


def main() -> None:
    parser = argparse.ArgumentParser(description="Render the Transformer design document to HTML and PDF.")
    parser.add_argument("--html-only", action="store_true")
    args = parser.parse_args()
    build_html()
    print(f"generated {HTML}")
    if not args.html_only:
        print_pdf()


if __name__ == "__main__":
    main()
