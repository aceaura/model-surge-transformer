from __future__ import annotations

import argparse
import json
from pathlib import Path

import fitz
from PIL import Image, ImageDraw


DOCS = Path(__file__).resolve().parent
PDF = DOCS / "model-surge-transformer-design.pdf"
DEFAULT_SHOTS = Path(r"C:\Users\User\Documents\Claude\screenshots\model-surge-transformer")
REPORT = DOCS / "verification" / "pdf-validation.json"
REQUIRED = [
    "model-surge-transformer",
    "Canonical IR",
    "首字节",
    "跨协议",
    "流式",
    "有损",
    "旧 ModelSurge",
    "model-surge-agent",
    "代码证据",
    "本地代码引用",
    "当前 Relay",
    "开源转换平台调研",
    "LiteLLM",
    "Bifrost",
    "new-api",
    "选型结论",
    "硬约束对比矩阵",
    "IR 系 SDK 库",
    "OpaquePayload",
]


def main() -> None:
    parser = argparse.ArgumentParser(description="Validate text and render every PDF page for visual QA.")
    parser.add_argument("--shots", type=Path, default=DEFAULT_SHOTS)
    parser.add_argument("--dpi", type=int, default=110)
    args = parser.parse_args()
    args.shots.mkdir(parents=True, exist_ok=True)
    pages_dir = args.shots / "pages"
    sheets_dir = args.shots / "contact-sheets"
    pages_dir.mkdir(exist_ok=True)
    sheets_dir.mkdir(exist_ok=True)
    # 清掉上一轮样张，避免页数减少时残留旧页面或旧联系表被误当成最终结果。
    for old in pages_dir.glob("page-*.png"):
        old.unlink()
    for old in sheets_dir.glob("sheet-*.png"):
        old.unlink()

    doc = fitz.open(PDF)
    page_texts = [page.get_text("text") for page in doc]
    text = "\n".join(page_texts)
    missing = [term for term in REQUIRED if term not in text]
    suspicious = [token for token in ["�", "TODO", "TBD", "PLACEHOLDER", "待补充"] if token in text]
    blank_pages = []
    thin_pages = []
    page_rows = []
    scale = args.dpi / 72
    page_images = []

    for index, page in enumerate(doc):
        row = {
            "page": index + 1,
            "characters": len(page_texts[index].strip()),
            "width": round(page.rect.width, 2),
            "height": round(page.rect.height, 2),
        }
        page_rows.append(row)
        if len(page_texts[index].strip()) == 0:
            blank_pages.append(index + 1)
        elif len(page_texts[index].strip()) < 45:
            thin_pages.append(index + 1)
        pix = page.get_pixmap(matrix=fitz.Matrix(scale, scale), alpha=False)
        image_path = pages_dir / f"page-{index + 1:03d}.png"
        pix.save(image_path)
        page_images.append(image_path)

    thumb_w, thumb_h = 300, 424
    cols, rows = 4, 2
    sheet_files = []
    for start in range(0, len(page_images), cols * rows):
        chunk = page_images[start:start + cols * rows]
        sheet = Image.new("RGB", (cols * (thumb_w + 16) + 16, rows * (thumb_h + 38) + 16), "#dce5e1")
        draw = ImageDraw.Draw(sheet)
        for offset, image_path in enumerate(chunk):
            image = Image.open(image_path).convert("RGB")
            image.thumbnail((thumb_w, thumb_h))
            x = 16 + (offset % cols) * (thumb_w + 16)
            y = 16 + (offset // cols) * (thumb_h + 38)
            sheet.paste(image, (x, y))
            draw.text((x, y + thumb_h + 7), f"Page {start + offset + 1}", fill="#172521")
        sheet_path = sheets_dir / f"sheet-{start // (cols * rows) + 1:02d}.png"
        sheet.save(sheet_path)
        sheet_files.append(str(sheet_path))

    report = {
        "pdf": str(PDF),
        "bytes": PDF.stat().st_size,
        "pages": len(doc),
        "text_characters": len(text),
        "metadata": doc.metadata,
        "missing_required_terms": missing,
        "suspicious_tokens": suspicious,
        "blank_pages": blank_pages,
        "thin_pages": thin_pages,
        "page_details": page_rows,
        "rendered_pages": len(page_images),
        "contact_sheets": sheet_files,
    }
    REPORT.write_text(json.dumps(report, ensure_ascii=False, indent=2), encoding="utf-8")
    print(json.dumps({k: v for k, v in report.items() if k != "page_details"}, ensure_ascii=False, indent=2))
    if missing or suspicious or blank_pages:
        raise SystemExit(1)


if __name__ == "__main__":
    main()
