"""Record the README GIF with Python 3.10+, Playwright, Chromium and Pillow.

Run from the repo root in a Python virtual environment.

    python3 -m pip install playwright Pillow
    python3 -m playwright install chromium
    go build -o bin/qwork ./cmd/qwork
    python3 scripts/demo.py bin/qwork

The storyboard follows the plain-language feature list in the README:
choose the brain (model picker), try a copy without erasing the original
(branch + Tree map), change direction while work is running (steering),
turn files into a finished Word document, keep every version in Vault
(compare + restore), save a reusable trick (Tools), and say no to a
download (approval). Everything runs against a fake local provider, so
recording is fully offline and needs no API key. The provider also
answers the real tool calls (generate_docx, create_artifact, save_tool,
download_file), so the files, Vault versions, saved tool, and approval
card in the GIF are genuine qwork UI. The revision beat relies on
qwork's automatic turn versioning: editing a Vault-saved file in place
saves a new Vault version when the turn finishes.
"""
import json
import os
import shutil
import socket
import subprocess
import sys
import threading
import time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from io import BytesIO
from pathlib import Path
from tempfile import TemporaryDirectory
from urllib.request import urlopen

from PIL import Image, ImageDraw, ImageFont
from playwright.sync_api import sync_playwright

ROOT = Path(__file__).resolve().parents[1]
OUTPUT = ROOT / "docs/assets/qwork-demo.gif"

PLAN_Q = "Plan a coffee pop-up"
PLAN_A = ("Let's open **Morning Tide** at Saturday Market, 8 am to noon. "
          "Budget $120 for the stall and $2 per drink in supplies.")
PRICE_Q = "Set a $5 price"
PRICE_A = "Each cup contributes **$3**. Sell **40 cups** to cover the $120 stall fee."
RAIN_Q = "What if it rains?"
RAIN_A = ("If foot traffic halves, expect **60 cups**. You still clear the "
          "40-cup break-even point — keep batches small so nothing is wasted.")
SLOW_Q = "Draft ideas to attract customers to the stall."
SLOW_A = ("Try **free samples**, a loyalty card, and a chalkboard sign "
          "with the day's special.")
STEER_Q = "Actually, make it rain-friendly: a covered stall and smaller batches."
STEER_A = ("Updated for rain: book a **covered stall**, prep in **small batches of 10**, "
           "and keep the beans sealed until the sun comes out.")
DOC_Q = ("Turn this plan into a Word document, save the finished plan to Vault, "
         "and save a reusable pricing check.")
DOC_FINAL = ("Done — **morning-tide-plan.docx** is ready to download, saved to "
             "**Vault**, and the pricing check is saved as a reusable tool "
             "for future chats.")
REV_Q = "Test a $6 cup price instead: update the Word plan and save it as a new Vault version."
REV_FINAL = ("Updated at **$6 a cup**: break-even drops to **30 cups**. Saved as "
             "**Vault version 2** — version 1 at $5 is still there to compare or restore.")
DL_Q = "Download today's market price list from https://example.org/market-prices.json for me."
DL_FINAL = ("No problem — I didn't download anything. Ask again and allow it "
            "next time, or share the file and I'll work with it offline.")

ANSWERS = {
    PLAN_Q: PLAN_A,
    PRICE_Q: PRICE_A,
    RAIN_Q: RAIN_A,
    SLOW_Q: SLOW_A,
    STEER_Q: STEER_A,
}

TOOL_SCRIPT = '''"""Check a coffee pop-up price.

Usage: python3 "$QWORK_TOOLS_DIR/price_check.py" <price> <cups>
Costs: $2 of supplies per cup and a $120 stall fee.
"""

import sys

price = float(sys.argv[1])
cups = int(sys.argv[2])
margin = price - 2
print(f"break-even cups: {120 / margin:.0f}")
print(f"profit at {cups} cups: ${cups * margin - 120:.0f}")
'''


def docx_args(price):
    margin = price - 2
    breakeven = 120 // margin
    return {
        "filename": "morning-tide-plan.docx",
        "title": "Morning Tide — Saturday Market Plan",
        "subtitle": f"${price} per cup · $120 stall fee · $2 supplies per cup",
        "blocks": [
            {"type": "heading", "text": "The plan at a glance"},
            {"type": "paragraph",
             "text": f"Open **Morning Tide** at Saturday Market, 8 am to noon, "
                     f"selling every cup at **${price}**. Each cup contributes "
                     f"**${margin}** after its $2 of supplies."},
            {"type": "bullet", "text": f"Break-even: **{breakeven} cups** covers the $120 stall fee."},
            {"type": "bullet", "text": "Rain plan: covered stall, prep in small batches of 10."},
            {"type": "bullet", "text": "60 sea salt lattes, 36 honey oat lattes, 24 cold brews."},
            {"type": "heading", "text": "What the numbers look like"},
            {"type": "table", "rows": [
                ["Price", "Cups sold", "Profit"],
                [f"${price}", str(breakeven), "$0"],
                [f"${price}", "60", f"${60 * margin - 120}"],
                [f"${price}", "90", f"${90 * margin - 120}"],
            ]},
            {"type": "heading", "text": "Saturday schedule"},
            {"type": "number", "text": "**Friday evening** — brew the cold brew and chill it overnight."},
            {"type": "number", "text": "**7:00 am** — set up the espresso bar and test the grinder."},
            {"type": "number", "text": "**8:00 am** — open with two baristas."},
        ],
    }


def tool_message(call_id, name, args):
    return {"role": "assistant", "content": "", "tool_calls": [
        {"id": call_id, "type": "function", "function": {
            "name": name, "arguments": json.dumps(args)}}]}


class Provider(BaseHTTPRequestHandler):
    """Fake OpenAI-compatible provider: text answers plus real tool calls.

    The real qwork server stores every turn, executes the tools, and
    builds the tree; this provider only scripts what a model would say.
    """

    def _send(self, message, finish="stop"):
        data = json.dumps({"choices": [
            {"message": message, "finish_reason": finish}]}).encode()
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(data)))
        self.end_headers()
        self.wfile.write(data)

    def do_GET(self):
        # Model catalog for the picker (OpenAI-style list).
        data = json.dumps({"object": "list", "data": [
            {"id": "demo"}, {"id": "demo-mini"}]}).encode()
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(data)))
        self.end_headers()
        self.wfile.write(data)

    def do_POST(self):
        body = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
        messages = body["messages"]
        users = [m["content"] for m in messages
                 if m["role"] == "user" and isinstance(m.get("content"), str)]
        last_user = users[-1] if users else ""
        tools = [m["content"] for m in messages
                 if m["role"] == "tool" and isinstance(m.get("content"), str)]
        last_tool = tools[-1] if tools else ""
        all_tools = "\n".join(tools)
        print(f"provider: user={last_user[:60]!r} last_tool={last_tool[:200]!r}",
              file=sys.stderr, flush=True)

        # The steering beat: hold the first reply so the demo can change
        # its mind mid-flight; qwork then sends STEER_Q as the next turn.
        if last_user == SLOW_Q:
            time.sleep(6)

        if last_user == DOC_Q:
            if "Saved to Vault as version 1" in last_tool:
                self._send(tool_message("tool1", "save_tool", {
                    "name": "price_check.py",
                    "description": ("Check the coffee pop-up price: cups needed "
                                    "to break even and profit at a given price."),
                    "usage": 'python3 "$QWORK_TOOLS_DIR/price_check.py" <price> <cups>',
                    "tags": ["pricing", "coffee"],
                    "content": TOOL_SCRIPT,
                }), "tool_calls")
            elif "price_check.py" in last_tool:
                self._send({"role": "assistant", "content": DOC_FINAL})
            elif "morning-tide-plan.docx" in last_tool:
                self._send(tool_message("art1", "create_artifact", {
                    "path": "morning-tide-plan.docx",
                    "title": "Morning Tide plan",
                    "description": ("Saturday Market coffee pop-up plan at $5 a cup: "
                                    "break-even, drink mix, and prep schedule."),
                }), "tool_calls")
            else:
                self._send(tool_message("docx1", "generate_docx", docx_args(5)),
                           "tool_calls")
        elif last_user == REV_Q:
            # No explicit save call: qwork's turn versioning saves the
            # changed Vault-linked file as a new version at turn end.
            # (The artifact token in tool results is masked before model
            # calls, so a scripted save_artifact_version cannot reuse it.)
            if "morning-tide-plan.docx" in last_tool:
                self._send({"role": "assistant", "content": REV_FINAL})
            else:
                self._send(tool_message("docx2", "generate_docx", docx_args(6)),
                           "tool_calls")
        elif last_user == DL_Q:
            if "approval was not granted" in last_tool:
                self._send({"role": "assistant", "content": DL_FINAL})
            else:
                self._send(tool_message("dl1", "download_file", {
                    "url": "https://example.org/market-prices.json",
                    "file": "market-prices.json",
                }), "tool_calls")
        else:
            self._send({"role": "assistant", "content": ANSWERS[last_user]})

    def log_message(self, *args):
        pass


def end_card(size):
    img = Image.new("RGB", size, (16, 60, 53))
    draw = ImageDraw.Draw(img)
    try:
        font_title = ImageFont.load_default(size=92)
        font_sub = ImageFont.load_default(size=54)
    except TypeError:  # very old Pillow without sized default font
        font_title = font_sub = ImageFont.load_default()
    lines = [
        ("qwork", font_title, "#fff2ce"),
        ("Files in, finished work out.", font_sub, "#ffffff"),
        ("Branch · Steer · Vault · Reusable tools · Your choice of brain", font_sub, "#ffbb79"),
        ("One folder on your computer - copy it, take it anywhere.", font_sub, "#ffffff"),
    ]
    y = size[1] // 2 - 190
    for text, font, color in lines:
        box = draw.textbbox((0, 0), text, font=font)
        draw.text(((size[0] - (box[2] - box[0])) // 2, y), text, font=font, fill=color)
        y += (box[3] - box[1]) + 42
    return img


def record(page, url):
    page.set_default_timeout(15000)
    page.add_init_script("localStorage.setItem('qwork.theme', 'base16/catppuccin-latte')")
    page.goto(url)
    page.locator("#btn-sidebar").click()  # collapse sessions panel for width
    main = page.locator("#messages")
    branch = page.locator(".follow-panel:visible")
    popup = page.locator("#follow-prompt textarea")
    tree = page.locator("#follow-tree")
    frames, delays = [], []
    caption_box = [""]

    def caption(text):
        caption_box[0] = text

    def shoot(ms, target=None, click=False):
        page.wait_for_timeout(140)
        if target:
            target.hover()
            box = target.bounding_box()
            x = box["x"] + box["width"] * .55
            y = box["y"] + box["height"] * .88
            page.mouse.move(x, y)
            page.evaluate("""([x,y,click]) => {
              const cursor = document.createElement('div');
              cursor.id='demo-pointer';
              cursor.popover='manual';
              cursor.style.cssText='position:fixed;inset:auto;border:0;background:transparent;padding:0;width:0;height:0;margin:0;pointer-events:none;overflow:visible;left:'+x+'px;top:'+y+'px';
              cursor.innerHTML='<div style="filter:drop-shadow(0 1px 2px #0006)"><div style="background:#211f32;width:17px;height:23px;clip-path:polygon(0 0,100% 64%,53% 65%,33% 100%)"></div></div>';
              if(click) {
                const ring = document.createElement('div');
                ring.style.cssText='position:absolute;inset:-15px;border-radius:50%;border:3px solid #8741f4bb;background:#8741f422';
                cursor.prepend(ring);
              }
              document.body.append(cursor);
              cursor.showPopover();
            }""", [x, y, click])
        if caption_box[0]:
            page.evaluate("""text => {
              const c = document.createElement('div');
              c.id = 'demo-caption';
              c.popover = 'manual';
              c.style.cssText = 'position:fixed;inset:auto;top:66px;left:50%;transform:translateX(-50%);background:#211f32;color:#fff;padding:10px 18px;border-radius:22px;font:bold 15px system-ui;box-shadow:0 4px 16px #0007;max-width:88%;text-align:center';
              c.textContent = text;
              document.body.append(c);
              c.showPopover();
            }""", caption_box[0])
        png = page.screenshot(caret="hide", animations="disabled")
        frames.append(Image.open(BytesIO(png)).convert("RGB"))
        delays.append(ms)
        page.evaluate("document.getElementById('demo-pointer')?.remove();"
                      "document.getElementById('demo-caption')?.remove()")

    def tap(target):
        shoot(300, target)
        shoot(150, target, True)
        target.click()

    def send(field, question, panel, count):
        field.fill(question)
        field.press("Enter")
        panel.locator(".follow-icon").nth(count - 1).wait_for()
        page.locator('#follow-tabs button[aria-busy=true]').first.wait_for(state="hidden")

    def fork(index, turns):
        main.locator(".follow-icon").nth(index).click()
        send(popup, turns[0], branch, 1)

    def show_map():
        tap(page.locator("#show-tree"))
        tree.wait_for()
        shoot(2300)

    def jump(prompt):
        tap(tree.get_by_text(prompt, exact=True))
        tree.wait_for(state="hidden")

    def sidebar(open_):
        if page.locator("#btn-vault").is_visible() != open_:
            page.locator("#btn-sidebar").click()
            page.wait_for_timeout(250)

    def open_library(button, marker, detail_marker=None):
        sidebar(True)
        tap(page.locator(button))
        dialog = page.locator("#vault")
        dialog.wait_for()
        page.locator("#vault-list").get_by_text(marker).first.wait_for()
        if detail_marker:
            page.locator("#vault-detail").get_by_text(
                detail_marker).first.wait_for()
        page.wait_for_timeout(200)

    def close_library():
        tap(page.locator("#vault-close"))
        page.locator("#vault").wait_for(state="hidden")

    def back_to_main():
        page.locator("#follow-tabs").get_by_text("Main chat", exact=True).click()
        page.wait_for_timeout(200)

    # 1. You choose the brain: switch provider/model in the picker.
    caption("You choose the brain — switch anytime, no restart")
    pill = page.locator("#model-pill")
    pill.wait_for(state="visible")
    tap(pill)
    page.locator("#selection-picker").wait_for(state="visible")
    backup = page.locator("#provider-options").get_by_role(
        "button", name="Backup brain")
    backup.wait_for()
    shoot(1800, backup)
    tap(backup)
    page.locator("#pill-provider").get_by_text("Backup brain").wait_for()
    shoot(1500)
    tap(page.locator("#picker-done"))
    page.locator("#selection-picker").wait_for(state="hidden")
    caption("")

    # 2. A short plan in the main chat.
    send(page.locator("#input"), PLAN_Q, main, 1)
    send(page.locator("#input"), PRICE_Q, main, 2)
    shoot(1200)

    # 3. Try a copy: branch the first reply, peek at the map, come back.
    caption("Try a copy — your original stays untouched")
    fork(0, [RAIN_Q])
    shoot(1500)
    show_map()
    jump(RAIN_Q)
    shoot(1500)
    back_to_main()
    caption("")

    # 4. Change direction while work is running (steering).
    caption("Change your mind while it's still working")
    field = page.locator("#input")
    field.fill(SLOW_Q)
    field.press("Enter")
    page.wait_for_timeout(1000)
    shoot(2000)
    field.fill(STEER_Q)
    shoot(1300, field)
    field.press("Enter")
    main.locator(".follow-icon").nth(2).wait_for()
    page.locator('#follow-tabs button[aria-busy=true]').first.wait_for(state="hidden")
    shoot(1600)
    caption("")

    # 5. Files in, finished work out: a real Word document, saved to Vault,
    #    plus a reusable pricing check saved as a tool.
    caption("Files in, finished work out — a real Word plan")
    send(page.locator("#input"), DOC_Q, main, 4)
    shoot(1800)

    tap(page.locator("#btn-files"))
    dialog = page.locator("#vault")
    dialog.wait_for()
    page.locator("#vault-detail").get_by_role(
        "heading", name="morning-tide-plan.docx").wait_for()
    caption("Preview it right here, ready to download")
    tap(page.locator("#vault-detail").get_by_role("button", name="Preview").first)
    page.locator("#document-viewer .doc-stage").get_by_text("Morning Tide").first.wait_for()
    shoot(2100)
    tap(page.locator("#document-viewer .close"))
    page.locator("#document-viewer").wait_for(state="hidden")
    close_library()

    # 6. Vault keeps the finished plan (version 1 for now).
    caption("Vault keeps every finished file and its versions")
    open_library("#btn-vault", "Morning Tide plan", "Version history")
    shoot(2100)
    close_library()

    # 7. Tools: the reusable pricing check saved in step 5.
    caption("A reusable trick — saved once, used in any chat")
    open_library("#btn-tools", "price_check.py", "Version history")
    shoot(2100)
    close_library()
    sidebar(False)

    # 8. Revise the price: same Word file, saved as Vault version 2.
    caption("Update the file — the old version is still saved")
    send(page.locator("#input"), REV_Q, main, 5)
    shoot(1500)
    caption("Compare versions, or restore an old one anytime")
    open_library("#btn-vault", "Morning Tide plan", "Version 2")
    detail = page.locator("#vault-detail")
    tap(detail.get_by_role("button", name="Compare with"))
    detail.get_by_text("Content differs").first.wait_for()
    shoot(1900)
    tap(detail.get_by_role("button", name="Close comparison"))
    tap(detail.locator(".vault-row").filter(has_text="Version 1").first)
    detail.get_by_text("Restore this version").first.wait_for()
    shoot(2000)
    close_library()
    sidebar(False)
    caption("")

    # 9. Locked room: the download stops and waits for a yes.
    caption("Nothing leaves your workspace without your OK")
    deny = page.get_by_role("button", name="Deny", exact=True)
    field.fill(DL_Q)
    field.press("Enter")
    deny.wait_for()
    shoot(1900, deny)
    tap(deny)
    caption("You said no — so it stopped")
    main.locator(".follow-icon").nth(5).wait_for()
    page.locator('#follow-tabs button[aria-busy=true]').first.wait_for(state="hidden")
    shoot(2000)
    caption("")

    # 10. Every path in one map; end back on the finished plan.
    caption("Every path in one map — and one folder that holds it all")
    show_map()
    jump(DOC_Q)
    shoot(2000)

    frames.append(end_card(frames[0].size))
    delays.append(3200)
    return frames, delays


def save(frames, delays):
    # Ship at 75% of the capture size: still crisp at README width, but a
    # much smaller GIF. A shared palette keeps unchanged text stable as
    # the pointer moves.
    frames = [f.resize((f.width * 3 // 4, f.height * 3 // 4)) for f in frames]
    strip = Image.new("RGB", (260, 186 * len(frames)))
    for i, frame in enumerate(frames):
        strip.paste(frame.resize((260, 186)), (0, 186 * i))
    palette = strip.quantize(255)
    indexed = [f.quantize(palette=palette, dither=Image.Dither.NONE) for f in frames]
    indexed[0].save(OUTPUT, save_all=True, append_images=indexed[1:], duration=delays,
                    loop=0, disposal=1, optimize=False)


def main():
    binary = Path(sys.argv[1]).resolve()
    with TemporaryDirectory() as folder, \
            ThreadingHTTPServer(("127.0.0.1", 0), Provider) as provider:
        threading.Thread(target=provider.serve_forever, daemon=True).start()
        with socket.socket() as sock:
            sock.bind(("127.0.0.1", 0))
            address = "127.0.0.1:" + str(sock.getsockname()[1])
        Path(folder, "demo.key").write_text("local-demo\n")
        # Two demo connections to the same fake provider, so the picker can
        # show a real switch ("OpenAI" -> "Backup brain") with no restart.
        Path(folder, "qwork.toml").write_text(
            '[provider]\nname="openai"\nmodel="demo"\napi_key_path="demo.key"\n'
            f'base_url="http://127.0.0.1:{provider.server_port}/v1"\n'
            '[providers.backup]\ntype="openai"\nname="Backup brain"\nmodel="demo-mini"\n'
            'api_key_path="demo.key"\n'
            f'base_url="http://127.0.0.1:{provider.server_port}/v1"\n'
        )
        server = subprocess.Popen([binary, "-listen", address, "serve"], cwd=folder,
                                  env={**os.environ, "QWORK_NO_BROWSER": "1"})
        try:
            url = "http://" + address
            for _ in range(60):
                try:
                    with urlopen(url, timeout=1):
                        break
                except OSError:
                    time.sleep(.1)
            with sync_playwright() as pw:
                browser = pw.chromium.launch(executable_path=shutil.which("chromium"))
                page = browser.new_page(viewport={"width": 1040, "height": 744}, device_scale_factor=2)
                frames, delays = record(page, url)
                browser.close()
        finally:
            server.terminate()
            server.wait()
            provider.shutdown()
        save(frames, delays)


if __name__ == "__main__":
    main()
