# Glass link

Share a site as live pictures. The code stays on your server, and the viewer's own device signs your terms.

## How it works
- Your site runs in a hidden browser on your server. The viewer gets only the squares of the picture that changed, and sends back clicks and keys.
- The code works once. The viewer's device then makes its own key, signs your terms and the exact files shown, and signs again on every visit.
- Every screen carries their name, your notice, and a hidden mark that tells you who leaked a screenshot.
- For your most sensitive work, make a link that opens only in the Windows app. Its window is black in screenshots.

## Status
Early. Tested on Windows 11 with Edge. It builds for Linux, but has not been run there yet, and nobody outside the project has reviewed its security.

## Run it
- Try it with `sample/index.html`, a small made-up site
- Windows: double-click `Start-Glass-Link.cmd`
- Anywhere: `go build -o glasslink . && ./glasslink` (needs Go 1.25+ and Chromium, Chrome or Edge)
- Check a signed record: `glasslink verify evidence-xxxx.json`
- Build the Windows app: `go build -ldflags "-H windowsgui -s -w" -o glasslink-viewer.exe ./viewer`, and keep it next to the server
- Test: `go test ./...`, `node tests/browser_test.js` (browser), `python tests/app_test.py` (app, needs Pillow), `node tests/measure.js slow` (bad connection)

## On a server
Put it behind an HTTPS proxy. Browsers only allow device keys over HTTPS.

| Setting | Meaning | Default |
|---|---|---|
| `GLASS_URL` | the public https address | the local address |
| `GLASS_LISTEN` | where to listen | `127.0.0.1:4600` |
| `GLASS_DATA` | links, keys and signed records | `data` |
| `GLASS_VIEWERS` | most people viewing at once | `3` |
| `GLASS_BROWSER` | path to the browser | found by itself |
| `GLASS_APP` | the Windows app to offer on app-only links | `glasslink-viewer.exe` next to the server |

## What it does not do
- Stop someone rebuilding the look from what they can see
- Stop a phone camera, or someone who edits this open-source app or writes their own. They still have to sign, and what they see still carries their name
- Prove who is sitting at the device, or that they own the email they typed
- Load anything from other websites
- Work with screen readers or phone keyboards

## Licence
MIT. See `LICENSE`.
