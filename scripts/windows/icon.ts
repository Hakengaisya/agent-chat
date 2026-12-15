import { mkdirSync, readFileSync, writeFileSync } from 'node:fs';
import path from 'node:path';
import { pathToFileURL } from 'node:url';
import { deflateSync } from 'node:zlib';

const ICON_SIZES = [16, 20, 24, 32, 40, 48, 64, 96, 128, 256];
const LOGO_SIZE = 128;

interface RGBA {
  r: number;
  g: number;
  b: number;
  a: number;
}

interface Point {
  x: number;
  y: number;
}

interface Segment {
  x1: number;
  y1: number;
  x2: number;
  y2: number;
}

interface RectShape {
  kind: 'rect';
  x: number;
  y: number;
  width: number;
  height: number;
  rx: number;
  fill: RGBA | null;
  stroke: RGBA | null;
  strokeWidth: number;
}

interface CircleShape {
  kind: 'circle';
  cx: number;
  cy: number;
  r: number;
  fill: RGBA | null;
  stroke: RGBA | null;
  strokeWidth: number;
}

interface PathShape {
  kind: 'path';
  segments: Segment[];
  stroke: RGBA | null;
  strokeWidth: number;
}

type Shape = RectShape | CircleShape | PathShape;

interface ParsedSvg {
  viewX: number;
  viewY: number;
  viewW: number;
  viewH: number;
  shapes: Shape[];
}

const CRC_TABLE = (() => {
  const table = new Uint32Array(256);
  for (let i = 0; i < 256; i++) {
    let c = i;
    for (let k = 0; k < 8; k++) c = c & 1 ? 0xedb88320 ^ (c >>> 1) : c >>> 1;
    table[i] = c >>> 0;
  }
  return table;
})();

function crc32(buf: Buffer): number {
  let c = 0xffffffff;
  for (let i = 0; i < buf.length; i++) c = CRC_TABLE[(c ^ buf[i]!) & 0xff]! ^ (c >>> 8);
  return (c ^ 0xffffffff) >>> 0;
}

function pngChunk(type: string, data: Buffer): Buffer {
  const head = Buffer.alloc(8 + data.length + 4);
  head.writeUInt32BE(data.length, 0);
  head.write(type, 4, 4, 'ascii');
  data.copy(head, 8);
  head.writeUInt32BE(crc32(head.subarray(4, 8 + data.length)), 8 + data.length);
  return head;
}

function encodePng(width: number, height: number, pixels: Uint8Array): Buffer {
  const raw = Buffer.alloc(height * (1 + width * 4));
  for (let y = 0; y < height; y++) {
    const rowStart = y * (1 + width * 4);
    raw[rowStart] = 0;
    raw.set(pixels.subarray(y * width * 4, (y + 1) * width * 4), rowStart + 1);
  }
  const ihdr = Buffer.alloc(13);
  ihdr.writeUInt32BE(width, 0);
  ihdr.writeUInt32BE(height, 4);
  ihdr[8] = 8; // bit depth
  ihdr[9] = 6; // RGBA
  ihdr[10] = 0;
  ihdr[11] = 0;
  ihdr[12] = 0;
  const sig = Buffer.from([137, 80, 78, 71, 13, 10, 26, 10]);
  return Buffer.concat([
    sig,
    pngChunk('IHDR', ihdr),
    pngChunk('IDAT', deflateSync(raw, { level: 9 })),
    pngChunk('IEND', Buffer.alloc(0)),
  ]);
}

function encodeDibFrame(size: number, pixels: Uint8Array): Buffer {
  const andRowBytes = Math.ceil(size / 32) * 4;
  const headerSize = 40;
  const xorSize = size * size * 4;
  const andSize = andRowBytes * size;
  const buf = Buffer.alloc(headerSize + xorSize + andSize);
  buf.writeUInt32LE(headerSize, 0);
  buf.writeInt32LE(size, 4);
  buf.writeInt32LE(size * 2, 8);
  buf.writeUInt16LE(1, 12);
  buf.writeUInt16LE(32, 14);
  buf.writeUInt32LE(0, 16);
  buf.writeUInt32LE(xorSize + andSize, 20);
  for (let y = 0; y < size; y++) {
    const srcY = size - 1 - y;
    const dstRow = headerSize + y * size * 4;
    const andRow = headerSize + xorSize + y * andRowBytes;
    for (let x = 0; x < size; x++) {
      const si = (srcY * size + x) * 4;
      const di = dstRow + x * 4;
      const a = pixels[si + 3]!;
      buf[di] = pixels[si + 2]!;
      buf[di + 1] = pixels[si + 1]!;
      buf[di + 2] = pixels[si]!;
      buf[di + 3] = a;
      if (a === 0) {
        const byteIdx = andRow + (x >>> 3);
        buf[byteIdx] = buf[byteIdx]! | (0x80 >>> (x & 7));
      }
    }
  }
  return buf;
}

function parseAttributes(raw: string): Record<string, string> {
  const attrs: Record<string, string> = {};
  const re = /([a-zA-Z_:][a-zA-Z0-9_.:-]*)\s*=\s*(?:"([^"]*)"|'([^']*)')/g;
  let m: RegExpExecArray | null;
  while ((m = re.exec(raw)) !== null) {
    attrs[m[1]!] = m[2] ?? m[3] ?? '';
  }
  return attrs;
}

function parseColor(value: string | undefined, opacityRaw: string | undefined): RGBA | null {
  if (!value || value === 'none' || value === 'transparent') return null;
  const opacity = opacityRaw === undefined ? 1 : clamp01(Number(opacityRaw));
  const hex = value.trim().toLowerCase();
  if (/^#[0-9a-f]{3}$/.test(hex)) {
    return {
      r: parseInt(hex[1]! + hex[1]!, 16),
      g: parseInt(hex[2]! + hex[2]!, 16),
      b: parseInt(hex[3]! + hex[3]!, 16),
      a: opacity,
    };
  }
  if (/^#[0-9a-f]{6}$/.test(hex)) {
    return {
      r: parseInt(hex.slice(1, 3), 16),
      g: parseInt(hex.slice(3, 5), 16),
      b: parseInt(hex.slice(5, 7), 16),
      a: opacity,
    };
  }
  throw new Error(`Unsupported SVG color value: ${value}`);
}

function parsePathSegments(d: string): Segment[] {
  const tokens = d.match(/[a-zA-Z]|[-+]?(?:\d+\.?\d*|\.\d+)(?:[eE][-+]?\d+)?/g);
  if (!tokens) return [];
  const segments: Segment[] = [];
  let i = 0;
  let cmd = '';
  let cx = 0;
  let cy = 0;
  let sx = 0;
  let sy = 0;
  const num = () => {
    const val = Number(tokens[i++]);
    if (!Number.isFinite(val)) throw new Error(`Invalid SVG path number in: ${d}`);
    return val;
  };
  const pushSeg = (x1: number, y1: number, x2: number, y2: number) => {
    if (x1 !== x2 || y1 !== y2) segments.push({ x1, y1, x2, y2 });
  };
  const flattenCubic = (p0: Point, p1: Point, p2: Point, p3: Point) => {
    const steps = 24;
    let prev = p0;
    for (let s = 1; s <= steps; s++) {
      const t = s / steps;
      const u = 1 - t;
      const next = {
        x: u * u * u * p0.x + 3 * u * u * t * p1.x + 3 * u * t * t * p2.x + t * t * t * p3.x,
        y: u * u * u * p0.y + 3 * u * u * t * p1.y + 3 * u * t * t * p2.y + t * t * t * p3.y,
      };
      pushSeg(prev.x, prev.y, next.x, next.y);
      prev = next;
    }
  };
  while (i < tokens.length) {
    const tok = tokens[i]!;
    if (/^[a-zA-Z]$/.test(tok)) {
      cmd = tok;
      i++;
    }
    switch (cmd) {
      case 'M':
        cx = num();
        cy = num();
        sx = cx;
        sy = cy;
        cmd = 'L';
        break;
      case 'm':
        cx += num();
        cy += num();
        sx = cx;
        sy = cy;
        cmd = 'l';
        break;
      case 'L': {
        const nx = num();
        const ny = num();
        pushSeg(cx, cy, nx, ny);
        cx = nx;
        cy = ny;
        break;
      }
      case 'l': {
        const nx = cx + num();
        const ny = cy + num();
        pushSeg(cx, cy, nx, ny);
        cx = nx;
        cy = ny;
        break;
      }
      case 'H': {
        const nx = num();
        pushSeg(cx, cy, nx, cy);
        cx = nx;
        break;
      }
      case 'h': {
        const nx = cx + num();
        pushSeg(cx, cy, nx, cy);
        cx = nx;
        break;
      }
      case 'V': {
        const ny = num();
        pushSeg(cx, cy, cx, ny);
        cy = ny;
        break;
      }
      case 'v': {
        const ny = cy + num();
        pushSeg(cx, cy, cx, ny);
        cy = ny;
        break;
      }
      case 'C': {
        const p1 = { x: num(), y: num() };
        const p2 = { x: num(), y: num() };
        const p3 = { x: num(), y: num() };
        flattenCubic({ x: cx, y: cy }, p1, p2, p3);
        cx = p3.x;
        cy = p3.y;
        break;
      }
      case 'c': {
        const p1 = { x: cx + num(), y: cy + num() };
        const p2 = { x: cx + num(), y: cy + num() };
        const p3 = { x: cx + num(), y: cy + num() };
        flattenCubic({ x: cx, y: cy }, p1, p2, p3);
        cx = p3.x;
        cy = p3.y;
        break;
      }
      case 'Z':
      case 'z':
        pushSeg(cx, cy, sx, sy);
        cx = sx;
        cy = sy;
        cmd = '';
        break;
      default:
        throw new Error(`Unsupported SVG path command "${cmd}" in: ${d}`);
    }
  }
  return segments;
}

function parseSvg(svgText: string): ParsedSvg {
  const cleaned = svgText.replace(/<!--[\s\S]*?-->/g, '');
  const rootMatch = /<svg\b([^>]*)>/i.exec(cleaned);
  if (!rootMatch) throw new Error('Input file does not contain an <svg> element.');
  const rootAttrs = parseAttributes(rootMatch[1]!);
  const viewParts = (rootAttrs.viewBox ?? '0 0 32 32')
    .trim()
    .split(/[\s,]+/)
    .map(Number);
  if (viewParts.length !== 4 || viewParts.some((v) => !Number.isFinite(v))) {
    throw new Error('Invalid SVG viewBox attribute.');
  }
  const [viewX, viewY, viewW, viewH] = viewParts as [number, number, number, number];
  if (viewW <= 0 || viewH <= 0 || viewW !== viewH) {
    throw new Error('Expected a square SVG viewBox for Windows icon generation.');
  }
  const shapes: Shape[] = [];
  const elemRe = /<(rect|circle|path)\b([^>]*?)\/?\s*>/gi;
  let m: RegExpExecArray | null;
  while ((m = elemRe.exec(cleaned)) !== null) {
    const tag = m[1]!.toLowerCase();
    const attrs = parseAttributes(m[2]!);
    const fill = parseColor(attrs.fill ?? rootAttrs.fill, attrs['fill-opacity']);
    const stroke = parseColor(attrs.stroke ?? rootAttrs.stroke, attrs['stroke-opacity']);
    const strokeWidth = Number(attrs['stroke-width'] ?? rootAttrs['stroke-width'] ?? '1');
    if (tag === 'rect') {
      shapes.push({
        kind: 'rect',
        x: Number(attrs.x ?? 0),
        y: Number(attrs.y ?? 0),
        width: Number(attrs.width ?? 0),
        height: Number(attrs.height ?? 0),
        rx: Number(attrs.rx ?? attrs.ry ?? 0),
        fill,
        stroke,
        strokeWidth,
      });
    } else if (tag === 'circle') {
      shapes.push({
        kind: 'circle',
        cx: Number(attrs.cx ?? 0),
        cy: Number(attrs.cy ?? 0),
        r: Number(attrs.r ?? 0),
        fill,
        stroke,
        strokeWidth,
      });
    } else if (tag === 'path') {
      shapes.push({
        kind: 'path',
        segments: parsePathSegments(attrs.d ?? ''),
        stroke,
        strokeWidth,
      });
    }
  }
  if (shapes.length === 0) throw new Error('No supported SVG primitives found.');
  return { viewX, viewY, viewW, viewH, shapes };
}

function clamp01(v: number): number {
  return v <= 0 ? 0 : v >= 1 ? 1 : v;
}

function roundedRectSdf(px: number, py: number, s: RectShape): number {
  const hw = s.width / 2;
  const hh = s.height / 2;
  const r = Math.min(s.rx, hw, hh);
  const dx = Math.abs(px - (s.x + hw)) - (hw - r);
  const dy = Math.abs(py - (s.y + hh)) - (hh - r);
  const outside = Math.hypot(Math.max(dx, 0), Math.max(dy, 0));
  const inside = Math.min(Math.max(dx, dy), 0);
  return outside + inside - r;
}

function distToSegments(px: number, py: number, segments: Segment[]): number {
  let minSq = Infinity;
  for (let i = 0; i < segments.length; i++) {
    const seg = segments[i]!;
    const dx = seg.x2 - seg.x1;
    const dy = seg.y2 - seg.y1;
    const lenSq = dx * dx + dy * dy;
    let t = lenSq === 0 ? 0 : ((px - seg.x1) * dx + (py - seg.y1) * dy) / lenSq;
    if (t < 0) t = 0;
    else if (t > 1) t = 1;
    const ex = px - (seg.x1 + t * dx);
    const ey = py - (seg.y1 + t * dy);
    const dSq = ex * ex + ey * ey;
    if (dSq < minSq) minSq = dSq;
  }
  return Math.sqrt(minSq);
}

function rasterize(svg: ParsedSvg, size: number): Uint8Array {
  const out = new Uint8Array(size * size * 4);
  const samples = size <= 64 ? 4 : 2;
  const invSamples = 1 / (samples * samples);
  const pxScale = svg.viewW / size;
  const aa = pxScale * 0.5;

  for (let y = 0; y < size; y++) {
    for (let x = 0; x < size; x++) {
      let accR = 0;
      let accG = 0;
      let accB = 0;
      let accA = 0;

      for (let sy = 0; sy < samples; sy++) {
        const py = svg.viewY + (y + (sy + 0.5) / samples) * pxScale;
        for (let sx = 0; sx < samples; sx++) {
          const px = svg.viewX + (x + (sx + 0.5) / samples) * pxScale;
          let r = 0;
          let g = 0;
          let b = 0;
          let a = 0;

          const blend = (color: RGBA, cov: number) => {
            const sa = color.a * cov;
            if (sa <= 0) return;
            const outA = sa + a * (1 - sa);
            r = (color.r * sa + r * a * (1 - sa)) / outA;
            g = (color.g * sa + g * a * (1 - sa)) / outA;
            b = (color.b * sa + b * a * (1 - sa)) / outA;
            a = outA;
          };

          for (let i = 0; i < svg.shapes.length; i++) {
            const shape = svg.shapes[i]!;
            if (shape.kind === 'rect') {
              const d = roundedRectSdf(px, py, shape);
              if (shape.fill) blend(shape.fill, clamp01(0.5 - d / aa));
              if (shape.stroke && shape.strokeWidth > 0) {
                const sd = Math.abs(d) - shape.strokeWidth * 0.5;
                blend(shape.stroke, clamp01(0.5 - sd / aa));
              }
            } else if (shape.kind === 'circle') {
              const d = Math.hypot(px - shape.cx, py - shape.cy) - shape.r;
              if (shape.fill) blend(shape.fill, clamp01(0.5 - d / aa));
              if (shape.stroke && shape.strokeWidth > 0) {
                const sd = Math.abs(d) - shape.strokeWidth * 0.5;
                blend(shape.stroke, clamp01(0.5 - sd / aa));
              }
            } else if (shape.kind === 'path' && shape.stroke && shape.strokeWidth > 0) {
              const d = distToSegments(px, py, shape.segments) - shape.strokeWidth * 0.5;
              blend(shape.stroke, clamp01(0.5 - d / aa));
            }
          }

          accR += r * a;
          accG += g * a;
          accB += b * a;
          accA += a;
        }
      }

      const idx = (y * size + x) * 4;
      const finalA = accA * invSamples;
      if (finalA > 0) {
        out[idx] = Math.round(Math.min(255, accR / accA));
        out[idx + 1] = Math.round(Math.min(255, accG / accA));
        out[idx + 2] = Math.round(Math.min(255, accB / accA));
        out[idx + 3] = Math.round(Math.min(255, finalA * 255));
      }
    }
  }
  return out;
}

function encodeIco(entries: Array<{ size: number; data: Buffer }>): Buffer {
  const headerSize = 6 + entries.length * 16;
  const header = Buffer.alloc(headerSize);
  header.writeUInt16LE(0, 0);
  header.writeUInt16LE(1, 2);
  header.writeUInt16LE(entries.length, 4);
  let offset = headerSize;
  for (let i = 0; i < entries.length; i++) {
    const entry = entries[i]!;
    const pos = 6 + i * 16;
    header[pos] = entry.size === 256 ? 0 : entry.size;
    header[pos + 1] = entry.size === 256 ? 0 : entry.size;
    header[pos + 2] = 0;
    header[pos + 3] = 0;
    header.writeUInt16LE(1, pos + 4);
    header.writeUInt16LE(32, pos + 6);
    header.writeUInt32LE(entry.data.length, pos + 8);
    header.writeUInt32LE(offset, pos + 12);
    offset += entry.data.length;
  }
  return Buffer.concat([header, ...entries.map((e) => e.data)]);
}

export function verifyWindowsIconFile(icoPath: string): void {
  const buf = readFileSync(icoPath);
  if (buf.length < 6 || buf.readUInt16LE(0) !== 0 || buf.readUInt16LE(2) !== 1) {
    throw new Error(`Invalid ICO header in ${path.basename(icoPath)}`);
  }
  const count = buf.readUInt16LE(4);
  if (buf.length < 6 + count * 16) {
    throw new Error(`Truncated ICO directory in ${path.basename(icoPath)}`);
  }
  const found = new Set<number>();
  for (let i = 0; i < count; i++) {
    const pos = 6 + i * 16;
    const w = buf[pos] || 256;
    const h = buf[pos + 1] || 256;
    const bpp = buf.readUInt16LE(pos + 6);
    if (w === h && bpp === 32) found.add(w);
  }
  for (const size of ICON_SIZES) {
    if (!found.has(size)) {
      throw new Error(`Missing ${size}x${size} 32-bit frame in ${path.basename(icoPath)}`);
    }
  }
}

export function renderWindowsIcon(svgPath: string, outDir: string): { icoPath: string; logoPath: string } {
  const svg = parseSvg(readFileSync(svgPath, 'utf8'));
  mkdirSync(outDir, { recursive: true });
  const icoEntries: Array<{ size: number; data: Buffer }> = [];
  const logoPath = path.join(outDir, 'setup-logo.png');
  for (const size of ICON_SIZES) {
    const pixels = rasterize(svg, size);
    if (size === LOGO_SIZE) {
      writeFileSync(logoPath, encodePng(size, size, pixels));
    }
    const data = size === 256 ? encodePng(size, size, pixels) : encodeDibFrame(size, pixels);
    icoEntries.push({ size, data });
  }
  const icoPath = path.join(outDir, 'agent-chat.ico');
  writeFileSync(icoPath, encodeIco(icoEntries));
  verifyWindowsIconFile(icoPath);
  return { icoPath, logoPath };
}

if (process.argv[1] && import.meta.url === pathToFileURL(path.resolve(process.argv[1])).href) {
  const [svgArg, outArg] = process.argv.slice(2);
  if (!svgArg || !outArg) {
    process.stderr.write('Usage: node scripts/windows/icon.ts <svgPath> <outDir>\n');
    process.exit(2);
  }
  renderWindowsIcon(path.resolve(svgArg), path.resolve(outArg));
}
