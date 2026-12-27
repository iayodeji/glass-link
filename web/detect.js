// Finds whose hidden mark is in a screenshot. Works on crops; needs the picture at its original size or a common zoom.
async function whoLeaked(src, people) {
  const img = await createImageBitmap(await (await fetch(src)).blob()), out = [];
  for (const scale of [1, 1.25, 1.5, 2]) {
    const W = Math.round(img.width / scale), H = Math.round(img.height / scale); if (W < 200 || H < 200) continue;
    const c = new OffscreenCanvas(W, H), g = c.getContext('2d'); g.drawImage(img, 0, 0, W, H); const d = g.getImageData(0, 0, W, H).data;
    const L = new Float32Array(W * H), I = new Float64Array((W + 1) * (H + 1));
    for (let y = 0; y < H; y++) { let row = 0; for (let x = 0; x < W; x++) { const i = y * W + x, v = .3 * d[i * 4] + .59 * d[i * 4 + 1] + .11 * d[i * 4 + 2]; L[i] = v; row += v; I[(y + 1) * (W + 1) + x + 1] = I[y * (W + 1) + x + 1] + row; } }
    // Fold every 256px tile on top of each other: the page cancels out, the mark adds up.
    const F = new Float64Array(4096), N = new Float64Array(4096), R = 14;
    for (let y = 0; y < H; y++) for (let x = 0; x < W; x++) { const a = Math.max(0, x - R), b = Math.min(W, x + R + 1), e = Math.max(0, y - R), f = Math.min(H, y + R + 1);
      const m = (I[f * (W + 1) + b] - I[e * (W + 1) + b] - I[f * (W + 1) + a] + I[e * (W + 1) + a]) / ((b - a) * (f - e)), v = L[y * W + x] - m; if (Math.abs(v) > 5) continue; const k = ((y & 255) >> 2) * 64 + ((x & 255) >> 2); F[k] += v; N[k]++; }
    let mean = 0; for (let i = 0; i < 4096; i++) { F[i] = N[i] ? F[i] / N[i] : 0; mean += F[i] / 4096; }
    for (const p of people) { const P = new Float64Array(4096); for (let i = 0; i < 4096; i++) P[i] = p.chips[(i >> 7) * 32 + ((i & 63) >> 1)] === '1' ? 1 : -1;
      let best = -1e9, sum = 0, sq = 0; for (let sy = 0; sy < 64; sy++) for (let sx = 0; sx < 64; sx++) { let s = 0; for (let y = 0; y < 64; y++) { const r = ((y + sy) & 63) * 64; for (let x = 0; x < 64; x++) s += (F[y * 64 + x] - mean) * P[r + ((x + sx) & 63)]; } sum += s; sq += s * s; if (s > best) best = s; }
      const mu = sum / 4096; out.push({ name: p.name, id: p.id, score: +((best - mu) / Math.sqrt(sq / 4096 - mu * mu)).toFixed(1), scale }); }
  }
  return out.sort((a, b) => b.score - a.score).filter((x, i, a) => a.findIndex(y => y.id === x.id) === i);
}
