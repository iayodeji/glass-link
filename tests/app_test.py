"""python tests/app_test.py : opens the real app on this screen, screenshots it, clicks it, attacks it."""
import ctypes, json, os, re, subprocess as sp, tempfile, time, urllib.request, urllib.error
from ctypes import wintypes as w
from pathlib import Path
from PIL import Image, ImageGrab, ImageStat
ctypes.windll.shcore.SetProcessDpiAwareness(2); H = Path(__file__).resolve().parent.parent; OUT = H / "tests/out"; OUT.mkdir(exist_ok=True); u = ctypes.WinDLL("user32", use_last_error=True); bad = 0
for f, a in (("SetWindowDisplayAffinity", [w.HWND, w.DWORD]), ("PostMessageW", [w.HWND, w.UINT, w.WPARAM, w.LPARAM]), ("GetClientRect", [w.HWND, ctypes.c_void_p]), ("ClientToScreen", [w.HWND, ctypes.c_void_p]), ("SetWindowPos", [w.HWND, w.HWND, ctypes.c_int, ctypes.c_int, ctypes.c_int, ctypes.c_int, w.UINT])): getattr(u, f).argtypes = a
def ok(n, v, x=""):
    global bad; bad += not v; print("pass" if v else "FAIL", n, x)
D = tempfile.mkdtemp(dir=OUT, prefix="go-"); srv = sp.Popen([str(H / "glasslink.exe")], env={**os.environ, "GLASS_LISTEN": "127.0.0.1:0", "GLASS_DATA": D}, stdout=sp.PIPE, text=True); url = re.search(r"http\S+", srv.stdout.readline())[0]
def api(p, b=None): return json.load(urllib.request.urlopen(urllib.request.Request(url + p, None if b is None else json.dumps(b).encode(), {"content-type": "application/json", "origin": url.split("/owner")[0]})))
share = lambda: api("/share", {"path": str(H / "sample/index.html"), "name": "Jo", "email": "jo@example.com", "hours": "1", "opens": "app"})
def until(f, s=14):
    t = time.time()
    while time.time() - t < s:
        if v := f(): return v
        time.sleep(.05)
class App:
    def __init__(s, exe, link, code=""):
        s.log = Path(tempfile.mktemp(dir=OUT, suffix=".log")); s.p = sp.Popen([str(exe), "-link", link, "-email", "jo@example.com", "-code", code, "-accept-terms", "-log", str(s.log)])
    def text(s): return s.log.read_text(encoding="utf-8", errors="replace") if s.log.exists() else ""
    def drawn(s): return max([int(x) for x in re.findall(r"drawn (\d+)", s.text())] or [0])
    def ready(s):
        if not until(lambda: s.drawn() >= 1 or "refused" in s.text() or "ended" in s.text()) or not s.drawn(): return False
        s.h = int(re.search(r"window (\d+)", s.text())[1]); u.SetWindowPos(s.h, -1, 0, 0, 0, 0, 3); time.sleep(.9); return True
    def box(s):
        r, p = w.RECT(), w.POINT(); u.GetClientRect(s.h, ctypes.byref(r)); u.ClientToScreen(s.h, ctypes.byref(p)); return p.x, p.y, p.x + r.right, p.y + r.bottom
    def shot(s, f): i = ImageGrab.grab(bbox=s.box()); i.save(OUT / f); return "BLACK" if max(ImageStat.Stat(i.convert("RGB")).mean) < 3 else "picture visible"
    def click(s, x, y):
        k = ctypes.windll.user32.GetDpiForWindow(s.h) / 96; at = lambda dx=0: (int(y * k) << 16) | int((x + dx) * k)
        for d in (36, 24, 12, 0): u.PostMessageW(s.h, 0x200, 0, at(d)); time.sleep(.05)
        time.sleep(.5); n = s.drawn(); t = time.time(); u.PostMessageW(s.h, 0x201, 1, at()); u.PostMessageW(s.h, 0x202, 0, at()); return (time.time() - t) * 1000 if until(lambda: s.drawn() > n, 3) else 0
    def close(s): s.p.kill(); s.p.wait()
try:
    jo = share(); a = App(H / "glasslink-viewer.exe", jo["link"], jo["code"]); t = time.time(); ok("app opens the preview", a.ready(), f"{time.time()-t:.1f} s"); print("     key made in the security chip:", "chip true" in a.text())
    x1, y1, x2, y2 = a.box(); ok("window fits the screen", x1 >= 0 and y1 >= 0 and x2 <= u.GetSystemMetrics(0) and y2 <= u.GetSystemMetrics(1), f"{x2-x1} x {y2-y1} on {u.GetSystemMetrics(0)} x {u.GetSystemMetrics(1)}")
    ok("screenshot is black", a.shot("app-black.png") == "BLACK"); r = u.SetWindowDisplayAffinity(a.h, 0); ok("another program can't switch it off", not r, f"error {ctypes.get_last_error()}"); ok("still black after the attack", a.shot("app-black2.png") == "BLACK")
    ms = [a.click(54, y) for y in (204, 285, 122)]; ok("clicks work", all(ms), "ms: " + ", ".join(f"{m:.0f}" for m in ms)); n = a.drawn(); a.click(260, 42)
    for c in "kobo": u.PostMessageW(a.h, 0x102, ord(c), 0)
    ok("typing works", until(lambda: a.drawn() > n + 1, 4)); a.close(); time.sleep(.6)
    a = App(H / "glasslink-viewer.exe", jo["link"]); ok("same computer reopens with no code", a.ready()); L = next(x for x in api("/list") if x["id"] == jo["id"]); ev = Path(D) / f"evidence-{L['evidence'][0]}.json"
    ok("signed record names the app and checks out", "viewer: app" in json.loads(ev.read_text(encoding="utf-8"))["Text"] and sp.run([str(H / "glasslink.exe"), "verify", str(ev)], capture_output=True).returncode == 0); api("/end/" + jo["id"], {}); ok("ending the link closes it", until(lambda: "ended This link has ended" in a.text(), 5)); a.close()
    e = OUT / "edited-viewer.exe"; sp.run(["go", "build", "-ldflags", "-H windowsgui -X main.protection=off", "-o", str(e), "./viewer"], cwd=H, check=True); s = share(); a = App(e, s["link"], s["code"]); ok("EDITED app still gets in, and can be screenshotted (known limit)", a.ready() and a.shot("app-edited.png") == "picture visible"); a.click(54, 204); time.sleep(.5); a.shot("app-edited2.png"); a.close()
finally: srv.kill()
print(f"{bad} failed" if bad else "all passed")
