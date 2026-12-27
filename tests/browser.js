// Drives one hidden Edge over a private pipe, so there is no debugging port for anyone else to reach.
const { spawn } = require('child_process'), fs = require('fs'), os = require('os'), path = require('path');
const EDGE = process.env.GLASS_BROWSER || ['C:/Program Files (x86)/Microsoft/Edge/Application/msedge.exe', 'C:/Program Files/Google/Chrome/Application/chrome.exe', '/usr/bin/google-chrome', '/usr/bin/chromium', '/usr/bin/chromium-browser'].find(p => fs.existsSync(p));
class Browser {
  constructor() { this.id = 0; this.wait = new Map(); this.on = new Map(); }
  async start() {
    this.dir = fs.mkdtempSync(path.join(os.tmpdir(), 'glass-'));
    // Only this computer can be reached: a shared page can't call out or be sent anywhere else.
    this.p = spawn(EDGE, ['--headless=new', '--remote-debugging-pipe', '--user-data-dir=' + this.dir, '--no-first-run', '--disable-extensions', '--disable-sync',
      '--disable-background-networking', '--mute-audio', '--hide-scrollbars', '--host-resolver-rules=MAP * ~NOTFOUND , EXCLUDE 127.0.0.1', 'about:blank'], { stdio: ['ignore', 'ignore', 'ignore', 'pipe', 'pipe'], windowsHide: true });
    let buf = [];
    this.p.stdio[4].on('data', d => { let i; while ((i = d.indexOf(0)) >= 0) { buf.push(d.subarray(0, i)); this.got(JSON.parse(Buffer.concat(buf))); buf = []; d = d.subarray(i + 1); } if (d.length) buf.push(d); });
    this.p.stdio[3].on('error', () => {});
    this.p.on('exit', () => { this.dead = true; for (const w of this.wait.values()) w.no(new Error('browser closed')); this.wait.clear(); });
    await this.send('Browser.getVersion');
    return this;
  }
  got(m) {
    if (m.id) { const w = this.wait.get(m.id); this.wait.delete(m.id); if (w) m.error ? w.no(new Error(m.error.message)) : w.ok(m.result); return; }
    this.on.get(m.sessionId || '')?.(m.method, m.params);
  }
  send(method, params = {}, sessionId) {
    if (this.dead) return Promise.reject(new Error('browser closed'));
    return new Promise((ok, no) => { const id = ++this.id; this.wait.set(id, { ok, no }); this.p.stdio[3].write(JSON.stringify({ id, method, params, sessionId }) + '\0'); });
  }
  async page(handler = () => {}) {
    const { browserContextId } = await this.send('Target.createBrowserContext', { disposeOnDetach: true });
    await this.send('Browser.setDownloadBehavior', { behavior: 'deny', browserContextId });
    const { targetId } = await this.send('Target.createTarget', { url: 'about:blank', browserContextId });
    const { sessionId } = await this.send('Target.attachToTarget', { targetId, flatten: true });
    this.on.set(sessionId, handler);
    const send = (m, p) => this.send(m, p, sessionId);
    return { send, targetId, browserContextId,
      eval: async (expression) => { const r = await send('Runtime.evaluate', { expression, awaitPromise: true, returnByValue: true }); if (r.exceptionDetails) throw new Error(r.exceptionDetails.exception?.description || 'page error'); return r.result.value; },
      close: async () => { this.on.delete(sessionId); await this.send('Target.disposeBrowserContext', { browserContextId }).catch(() => {}); } };
  }
  async stop() { await this.send('Browser.close').catch(() => {}); if (!this.dead) await new Promise(r => { this.p.once('exit', r); setTimeout(() => { this.p.kill(); r(); }, 4000); }); try { fs.rmSync(this.dir, { recursive: true, force: true, maxRetries: 5, retryDelay: 200 }); } catch {} }
}
module.exports = { Browser };
