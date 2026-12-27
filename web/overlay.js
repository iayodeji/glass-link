(() => { if (window.top !== window) return;
const NAME = "@@NAME", CHIPS = "@@CHIPS";
const go = () => {
  const host = document.createElement('div'), root = host.attachShadow({ mode: 'closed' });
  const put = (e, css) => { for (const [k, v] of Object.entries(css)) e.style.setProperty(k, v, 'important'); };
  put(host, { all: 'initial', position: 'absolute', left: '0', top: '0', right: 'auto', bottom: 'auto', width: '100%', height: '100vh', 'max-width': 'none', 'max-height': 'none', margin: '0', padding: '0', border: '0', background: 'none', overflow: 'hidden', 'pointer-events': 'none', 'z-index': '2147483647', display: 'block' });
  const c = document.createElement('canvas'); c.width = c.height = 256; const g = c.getContext('2d');
  for (let i = 0; i < 1024; i++) { g.fillStyle = CHIPS[i] === '1' ? 'rgba(255,255,255,.008)' : 'rgba(0,0,0,.008)'; g.fillRect(i % 32 * 8, (i >> 5) * 8, 8, 8); }
  const hid = document.createElement('div'); put(hid, { position: 'absolute', inset: '0', background: 'url(' + c.toDataURL() + ')' }); root.append(hid);
  const w = document.createElement('canvas'); w.width = 380; w.height = 200; const t = w.getContext('2d'); t.translate(190, 100); t.rotate(-.42); t.font = '600 17px system-ui'; t.textAlign = 'center';
  const LINES = ['Private preview for ' + NAME, 'The owner does not allow AI to rebuild this']; LINES.forEach((l, i) => { t.font = (i ? '500 14px' : '600 17px') + ' system-ui'; t.fillStyle = 'rgba(0,0,0,.12)'; t.fillText(l, 1, i * 21 + 1); t.fillStyle = 'rgba(255,255,255,.15)'; t.fillText(l, 0, i * 21); });
  const vis = document.createElement('div'); put(vis, { position: 'absolute', inset: '0', background: 'url(' + w.toDataURL() + ')' }); root.append(vis);
  document.documentElement.append(host); host.popover = 'manual';
  // The marks are part of the page and as tall as it is, so they scroll in the same frame. A square then looks the same after scrolling and need not be sent again.
  const fit = () => { const b = document.body; put(host, { height: Math.max(innerHeight, b ? Math.max(b.scrollHeight, b.offsetHeight) : 0) + 'px' }); };
  fit(); addEventListener('resize', fit); const sized = new ResizeObserver(fit); const watch = () => { if (document.body) { sized.observe(document.body); fit(); } }; watch(); addEventListener('DOMContentLoaded', watch); addEventListener('load', fit);
  const top = () => { try { host.hidePopover(); } catch {} try { host.showPopover(); } catch {} }; top();
  new MutationObserver(() => { if (!host.isConnected) document.documentElement.append(host); top(); }).observe(document, { subtree: true, attributes: true, attributeFilter: ['open', 'popover'] });
  let list; const shut = () => { list?.remove(); list = null; };
  addEventListener('mousedown', e => { if (list && !e.composedPath().includes(host)) shut();
    const s = e.target.closest?.('select'); if (!s || s.multiple || s.disabled) return; e.preventDefault(); s.focus(); const r = s.getBoundingClientRect();
    list = document.createElement('div'); put(list, { position: 'absolute', left: r.left + scrollX + 'px', top: Math.min(r.bottom + 4, innerHeight - Math.min(320, s.options.length * 38 + 12)) + scrollY + 'px', 'min-width': r.width + 'px', 'max-height': '320px', overflow: 'auto', background: '#fff', color: '#111', 'border-radius': '10px', padding: '6px', font: '15px system-ui', 'pointer-events': 'auto', 'box-sizing': 'border-box' });
    [...s.options].forEach((o, i) => { const b = document.createElement('div'); b.textContent = o.text; put(b, { padding: '9px 12px', 'border-radius': '7px', cursor: 'pointer', background: i === s.selectedIndex ? '#ddd' : 'none' });
      b.onclick = () => { shut(); if (s.selectedIndex === i) return; s.selectedIndex = i; s.dispatchEvent(new Event('input', { bubbles: true })); s.dispatchEvent(new Event('change', { bubbles: true })); }; list.append(b); });
    root.append(list); }, true);
};
document.documentElement ? go() : new MutationObserver((_, o) => { if (document.documentElement) { o.disconnect(); go(); } }).observe(document, { childList: true }); })()