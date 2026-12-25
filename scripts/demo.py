"""Record the README GIF with Python 3.10+, Playwright, Chromium and Pillow.

Run from the repo root in a Python virtual environment.

    python3 -m pip install playwright Pillow
    python3 -m playwright install chromium
    go build -o bin/qwork ./cmd/qwork
    python3 scripts/demo.py bin/qwork
"""
import json
import os
import shutil
import socket
import subprocess
import sys
import threading
import time
from http.server import BaseHTTPRequestHandler, HTTPServer
from io import BytesIO
from pathlib import Path
from tempfile import TemporaryDirectory
from urllib.request import urlopen

from PIL import Image
from playwright.sync_api import sync_playwright

ROOT = Path(__file__).resolve().parents[1]
OUTPUT = ROOT / "docs/assets/qwork-demo.gif"

MENU = """```widget
<style>
body{margin:0;background:#103c35;color:#fff2ce}
main{display:flex;align-items:center;padding:26px 40px;gap:42px}
.art{position:relative;flex:0 0 178px;height:200px;border-radius:100px 100px 12px 12px;overflow:hidden;background:#ffae64}
.art:before{content:"";position:absolute;width:112px;height:112px;border-radius:50%;background:#ffe8ac;left:33px;top:26px}
.cup{position:absolute;left:31px;top:96px;width:100px;height:63px;background:#fff5d8;border-radius:5px 5px 46px 46px}
.cup:after{content:"";position:absolute;right:-30px;top:6px;border:10px solid #fff5d8;border-left:0;width:27px;height:27px;border-radius:0 40px 40px 0}
.saucer{position:absolute;left:16px;top:159px;width:137px;height:10px;border-radius:0 0 40px 40px;background:#fff5d8}
.hill{position:absolute;top:86px;left:-45px;width:270px;height:180px;background:#cc532e;transform:rotate(-18deg)}
section{flex:1}small{letter-spacing:3px;font:bold 12px sans-serif;color:#ffbb79}
h1{font:italic bold 46px Georgia,serif;margin:6px 0 18px}
p{display:flex;justify-content:space-between;font:19px Georgia,serif;margin:0;border-top:1px solid #ffffff50;padding:9px 0}
</style>
<main><div class=art><div class=hill></div><div class=cup></div><div class=saucer></div></div>
<section><small>SATURDAY MARKET &nbsp; / &nbsp; 8 AM – NOON</small><h1>Morning Tide</h1>
<p>Sea Salt Latte <b>$5</b></p><p>Honey Oat Latte <b>$5</b></p><p>Cold Brew <b>$5</b></p></section></main>
```"""

CALCULATOR = """```widget
<style>
body{margin:0;color:#103c35;background:#fff5df}
main{padding:24px 32px}
header,section{display:flex;justify-content:space-between;align-items:center}
header{font:bold 20px system-ui}
small{font:14px system-ui}
section{margin:24px 0 16px;align-items:baseline}
strong{font:bold 38px system-ui}
input{width:100%;accent-color:#116653;margin:16px 0}
b{font:600 16px system-ui}
#gain{background:#103c35;color:#fff5df;padding:8px 16px;border-radius:22px}
</style>
<main><header>Rainy day forecast <small>$2 per cup · $120 fixed costs</small></header>
<section><div><small>Cups sold</small><br><strong id=count></strong></div>
<div><small>Profit at $5</small><br><strong id=base></strong></div>
<div><small>Profit at $6</small><br><strong id=profit></strong></div><b id=gain></b></section>
<input type=range min=40 max=120 value=60 step=5 aria-label="Cups sold">
<header><small>40 cups</small><small>120 cups</small></header></main>
<script>
const slider = document.querySelector('input');
slider.oninput = () => {
  const n = Number(slider.value);
  count.textContent = n;
  base.textContent = '$' + (3*n - 120);
  profit.textContent = '$' + (4*n - 120);
  gain.textContent = '+$' + n + ' profit';
};
slider.oninput();
</script>
```"""

MAIN = [
    ("Plan a coffee pop-up", "Let's open **Morning Tide** at Saturday Market, 8 am to noon. Budget $120 for the stall and $2 per drink."),
    ("Set a $5 price", "Each cup contributes **$3**. Sell **40 cups** to cover the $120 stall fee."),
    ("Forecast 120 cups", "**$240 profit** on $600 of sales, after $240 in supplies and the $120 stall fee."),
    ("Split the drinks by flavor", "Prepare for **60 sea salt lattes**, **36 honey oat lattes** and **24 cold brews**."),
    ("Build a prep schedule", "**Friday evening** · Brew cold brew and chill overnight.\n\n**7:00 am** · Set up the espresso bar and test the grinder.\n\n**8:00 am** · Open with two baristas and a goal of 30 cups per hour."),
]
RAIN = [
    ("What if it rains?", "If foot traffic halves, expect **60 cups**. You still clear the 40-cup break-even point."),
    ("Compare 60 and 90 cups", "| Cups sold | Revenue | Costs | Profit |\n|---:|---:|---:|---:|\n| 60 | $300 | $240 | **$60** |\n| 90 | $450 | $300 | **$150** |\n\nEvery extra 10 drinks adds **$30** in profit."),
    ("How can we cut waste?", "Prepare 60 drinks' worth of milk and keep the rest sealed. Refill in batches of 10."),
]
DESIGN = [
    ("Design the menu", "Put **Morning Tide** above three drinks. Use one clear price for each."),
    ("Use a sunrise palette", "Pair pine green with apricot and cream for a warm, high-contrast sign."),
    ("Show the menu board", MENU),
]
PRICE = ("Test a $6 price with a slider", CALCULATOR)
ANSWERS = dict(MAIN + RAIN + DESIGN + [PRICE])


class Provider(BaseHTTPRequestHandler):
    """The real qwork server stores every turn and builds the tree."""

    def do_POST(self):
        body = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
        prompt = next(m["content"] for m in reversed(body["messages"]) if m["role"] == "user")
        answer = ANSWERS[prompt]
        message = {"role": "assistant", "content": answer}
        data = json.dumps({"choices": [{"message": message, "finish_reason": "stop"}]}).encode()
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(data)))
        self.end_headers()
        self.wfile.write(data)

    def log_message(self, *args):
        pass


def record(page, url):
    page.set_default_timeout(5000)
    page.add_init_script("localStorage.setItem('qwork.theme', 'base16/catppuccin-latte')")
    page.goto(url)
    page.locator("#btn-sidebar").click()
    main = page.locator("#messages")
    branch = page.locator(".follow-panel:visible")
    popup = page.locator("#follow-prompt textarea")
    tree = page.locator("#follow-tree")
    frames, delays = [], []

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
        png = page.screenshot(caret="hide", animations="disabled")
        frames.append(Image.open(BytesIO(png)).convert("RGB"))
        delays.append(ms)
        page.evaluate("document.getElementById('demo-pointer')?.remove()")

    def tap(target):
        shoot(400, target)
        shoot(170, target, True)
        target.click()

    def send(field, question, panel, count):
        field.fill(question)
        field.press("Enter")
        panel.locator(".follow-icon").nth(count - 1).wait_for()
        page.locator('#follow-tabs button[aria-busy=true]').first.wait_for(state="hidden")

    def fork(index, turns):
        main.locator(".follow-icon").nth(index).click()
        send(popup, turns[0][0], branch, 1)
        for i, (question, _) in enumerate(turns[1:], 2):
            send(branch.locator("textarea"), question, branch, i)

    def show_map():
        tap(page.locator("#show-tree"))
        tree.wait_for()
        shoot(2300)

    def jump(prompt):
        tap(tree.get_by_text(prompt, exact=True))
        tree.wait_for(state="hidden")

    for i, (question, _) in enumerate(MAIN, 1):
        send(page.locator("#input"), question, main, i)
    fork(1, RAIN)
    page.get_by_role("button", name="Hide follow-up: " + RAIN[0][0]).click()
    fork(0, DESIGN)
    branch.frame_locator("iframe").get_by_text("Morning Tide").wait_for()
    shoot(1500)
    show_map()
    jump(RAIN[1][0])
    shoot(1800)
    tap(branch.locator(".follow-icon").nth(1))
    popup.fill(PRICE[0])
    shoot(1450)
    tap(page.locator("#follow-prompt button[type=submit]"))
    slider = branch.frame_locator("iframe").get_by_role("slider")
    slider.wait_for()
    shoot(1600)
    slider.focus()
    for i in range(6):
        slider.press("ArrowRight")
        shoot(160 if i < 5 else 1800)
    assert branch.frame_locator("iframe").locator("#profit").inner_text() == "$240"
    show_map()
    assert tree.locator(".lane-headings strong").count() == 4
    jump(MAIN[-1][0])
    shoot(1800)
    show_map()
    jump(DESIGN[-1][0])
    branch.frame_locator("iframe").get_by_text("Morning Tide").wait_for()
    return frames, delays


def save(frames, delays):
    # A shared palette keeps unchanged text stable as the pointer moves.
    strip = Image.new("RGB", (260, 186 * len(frames)))
    for i, frame in enumerate(frames):
        strip.paste(frame.resize((260, 186)), (0, 186 * i))
    palette = strip.quantize(255)
    indexed = [f.quantize(palette=palette, dither=Image.Dither.NONE) for f in frames]
    indexed[0].save(OUTPUT, save_all=True, append_images=indexed[1:], duration=delays,
                    loop=0, disposal=1, optimize=False)


def main():
    binary = Path(sys.argv[1]).resolve()
    with TemporaryDirectory() as folder, HTTPServer(("127.0.0.1", 0), Provider) as provider:
        threading.Thread(target=provider.serve_forever, daemon=True).start()
        with socket.socket() as sock:
            sock.bind(("127.0.0.1", 0))
            address = "127.0.0.1:" + str(sock.getsockname()[1])
        Path(folder, "demo.key").write_text("local-demo\n")
        Path(folder, "qwork.toml").write_text(
            f'[provider]\nname="openai"\nmodel="demo"\napi_key_path="demo.key"\n'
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
