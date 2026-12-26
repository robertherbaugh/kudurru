// A QR code encoder for one purpose: an enrollment link on the screen
// (dev-docs/device-agent.md 2.1). Bytes only, error correction level L, as ISO/IEC
// 18004 describes it. Level L is enough for a screen and keeps the picture
// coarse, which cameras like.

/** Check bytes of one block at level L, by version (index 0 is version 1). */
const CHECK_BYTES = [
  7, 10, 15, 20, 26, 18, 20, 24, 30, 18, 20, 24, 26, 30, 22, 24, 28, 30, 28, 28, 28, 28, 30, 30, 26, 28, 30, 30, 30, 30, 30, 30, 30, 30, 30, 30, 30, 30, 30, 30,
];
/** Blocks at level L, by version. */
const BLOCKS = [1, 1, 1, 1, 1, 2, 2, 2, 2, 4, 4, 4, 4, 4, 6, 6, 6, 6, 7, 8, 8, 9, 9, 10, 12, 12, 12, 13, 14, 15, 16, 17, 18, 19, 19, 20, 21, 22, 24, 25];

export const QR_MAX_VERSION = BLOCKS.length;

/** The mask patterns: true inverts the module at row r, column c. */
export const QR_MASKS: ((r: number, c: number) => boolean)[] = [
  (r, c) => (r + c) % 2 === 0,
  (r) => r % 2 === 0,
  (_r, c) => c % 3 === 0,
  (r, c) => (r + c) % 3 === 0,
  (r, c) => (Math.floor(r / 2) + Math.floor(c / 3)) % 2 === 0,
  (r, c) => ((r * c) % 2) + ((r * c) % 3) === 0,
  (r, c) => (((r * c) % 2) + ((r * c) % 3)) % 2 === 0,
  (r, c) => (((r + c) % 2) + ((r * c) % 3)) % 2 === 0,
];

// Logarithms of GF(256) with the polynomial x^8 + x^4 + x^3 + x^2 + 1.
const EXP: number[] = [];
const LOG: number[] = [];
for (let i = 0, x = 1; i < 255; i++) {
  EXP[i] = x;
  LOG[x] = i;
  x = x << 1 >= 256 ? (x << 1) ^ 0x11d : x << 1;
}

function multiply(a: number, b: number): number {
  return a === 0 || b === 0 ? 0 : EXP[(LOG[a]! + LOG[b]!) % 255]!;
}

/** The Reed-Solomon check bytes of data: the remainder of the division by the
 * polynomial whose roots are the first n powers of 2. */
function checkBytes(data: number[], n: number): number[] {
  let generator = [1];
  for (let i = 0; i < n; i++) {
    const next = new Array<number>(generator.length + 1).fill(0);
    generator.forEach((g, j) => {
      next[j]! ^= g;
      next[j + 1]! ^= multiply(g, EXP[i]!);
    });
    generator = next;
  }
  const rest = [...data, ...new Array<number>(n).fill(0)];
  for (let i = 0; i < data.length; i++) {
    const lead = rest[i]!;
    if (lead === 0) continue;
    generator.forEach((g, j) => {
      rest[i + j]! ^= multiply(g, lead);
    });
  }
  return rest.slice(data.length);
}

/** value followed by the remainder of its division by a BCH generator. */
function withRemainder(value: number, generator: number, bits: number): number {
  let rest = value << bits;
  for (let i = 31 - Math.clz32(rest); i >= bits; i--) if ((rest >> i) & 1) rest ^= generator << (i - bits);
  return (value << bits) | rest;
}

/** The centers of the alignment patterns on one axis. */
function alignment(version: number): number[] {
  if (version === 1) return [];
  const count = Math.floor(version / 7) + 2;
  const last = version * 4 + 10;
  const step = version === 32 ? 26 : 2 * Math.ceil((last - 6) / (2 * (count - 1)));
  return [6, ...Array.from({ length: count - 1 }, (_, i) => last - (count - 2 - i) * step)];
}

/** The fixed parts of a version; undefined modules carry data. */
function frame(version: number): (boolean | undefined)[][] {
  const size = version * 4 + 17;
  const grid = Array.from({ length: size }, () => new Array<boolean | undefined>(size).fill(undefined));
  const set = (r: number, c: number, dark: boolean) => {
    if (r >= 0 && c >= 0 && r < size && c < size) grid[r]![c] = dark;
  };
  for (const [r, c] of [[3, 3], [3, size - 4], [size - 4, 3]] as const) {
    for (let y = -4; y <= 4; y++) for (let x = -4; x <= 4; x++) {
      const ring = Math.max(Math.abs(y), Math.abs(x));
      set(r + y, c + x, ring !== 2 && ring !== 4);
    }
  }
  for (let i = 8; i < size - 8; i++) {
    set(6, i, i % 2 === 0);
    set(i, 6, i % 2 === 0);
  }
  const centers = alignment(version);
  for (const r of centers) for (const c of centers) {
    const corner = (r === 6 && c === 6) || (r === 6 && c === size - 7) || (r === size - 7 && c === 6);
    if (corner) continue;
    for (let y = -2; y <= 2; y++) for (let x = -2; x <= 2; x++) set(r + y, c + x, Math.max(Math.abs(y), Math.abs(x)) !== 1);
  }
  // The places of the format, filled in when the mask is known.
  writeFormat(set, size, 0);
  if (version >= 7) {
    const info = withRemainder(version, 0x1f25, 12);
    for (let i = 0; i < 18; i++) {
      const dark = ((info >> i) & 1) === 1;
      set(Math.floor(i / 3), size - 11 + (i % 3), dark);
      set(size - 11 + (i % 3), Math.floor(i / 3), dark);
    }
  }
  return grid;
}

/** Level L and the mask, twice, and the module that is always dark. */
function writeFormat(set: (r: number, c: number, dark: boolean) => void, size: number, mask: number): void {
  const info = withRemainder((1 << 3) | mask, 0x537, 10) ^ 0x5412;
  for (let i = 0; i < 15; i++) {
    const dark = ((info >> i) & 1) === 1;
    if (i < 6) set(i, 8, dark);
    else if (i < 8) set(i + 1, 8, dark);
    else set(size - 15 + i, 8, dark);
    if (i < 8) set(8, size - 1 - i, dark);
    else if (i === 8) set(8, 7, dark);
    else set(8, 14 - i, dark);
  }
  set(size - 8, 8, true);
}

/** The data modules of a frame in the order the bits are laid down: two
 * columns at a time from the right, up and down in turn, without column 6. */
function dataModules(grid: (boolean | undefined)[][]): [number, number][] {
  const size = grid.length;
  const out: [number, number][] = [];
  let up = true;
  for (let right = size - 1; right > 0; right -= 2) {
    if (right === 6) right = 5;
    for (let i = 0; i < size; i++) {
      const r = up ? size - 1 - i : i;
      for (const c of [right, right - 1]) if (grid[r]![c] === undefined) out.push([r, c]);
    }
    up = !up;
  }
  return out;
}

/** The bytes of a version: mode, length, text, padding and check bytes, interleaved. */
function codewords(text: Uint8Array, version: number, total: number): number[] {
  const blocks = BLOCKS[version - 1]!;
  const check = CHECK_BYTES[version - 1]!;
  const room = total - blocks * check;
  const lengthBits = version < 10 ? 8 : 16;
  const bits: number[] = [];
  const push = (value: number, n: number) => {
    for (let i = n - 1; i >= 0; i--) bits.push((value >> i) & 1);
  };
  push(0b0100, 4);
  push(text.length, lengthBits);
  for (const b of text) push(b, 8);
  push(0, Math.min(4, room * 8 - bits.length));
  while (bits.length % 8 !== 0) bits.push(0);
  const data: number[] = [];
  for (let i = 0; i < bits.length; i += 8) data.push(parseInt(bits.slice(i, i + 8).join(''), 2));
  for (let pad = 0xec; data.length < room; pad ^= 0xec ^ 0x11) data.push(pad);

  // The last blocks are one byte longer when the bytes do not divide evenly.
  const short = Math.floor(room / blocks);
  const longer = room % blocks;
  const parts: { data: number[]; check: number[] }[] = [];
  for (let i = 0, at = 0; i < blocks; i++) {
    const n = short + (i >= blocks - longer ? 1 : 0);
    const part = data.slice(at, at + n);
    parts.push({ data: part, check: checkBytes(part, check) });
    at += n;
  }
  const out: number[] = [];
  for (let i = 0; i <= short; i++) for (const p of parts) if (i < p.data.length) out.push(p.data[i]!);
  for (let i = 0; i < check; i++) for (const p of parts) out.push(p.check[i]!);
  return out;
}

/** How hard a pattern is to read, by the four rules of the standard. */
function penalty(m: boolean[][]): number {
  const size = m.length;
  let score = 0;
  let dark = 0;
  for (const across of [true, false]) {
    for (let a = 0; a < size; a++) {
      const line = across ? m[a]! : m.map((row) => row[a]!);
      let run = 0;
      for (let b = 0; b < size; b++) {
        run = b > 0 && line[b] === line[b - 1] ? run + 1 : 1;
        if (run === 5) score += 3;
        else if (run > 5) score += 1;
      }
      const text = line.map((d) => (d ? '1' : '0')).join('');
      for (const finder of ['10111010000', '00001011101']) for (let at = text.indexOf(finder); at >= 0; at = text.indexOf(finder, at + 1)) score += 40;
      if (across) dark += line.filter(Boolean).length;
    }
  }
  for (let r = 1; r < size; r++) for (let c = 1; c < size; c++) {
    const d = m[r]![c];
    if (d === m[r - 1]![c] && d === m[r]![c - 1] && d === m[r - 1]![c - 1]) score += 3;
  }
  return score + 10 * Math.floor(Math.abs((dark * 20) / (size * size) - 10));
}

/** The modules of the QR code of a text, true for dark, without the quiet
 * zone; undefined when the text is too long for one. */
export function qrCode(text: string): boolean[][] | undefined {
  const bytes = new TextEncoder().encode(text);
  for (let version = 1; version <= QR_MAX_VERSION; version++) {
    const size = version * 4 + 17;
    // At most this fits; the exact number follows from the frame.
    if (bytes.length > (size * size) / 8) continue;
    const grid = frame(version);
    const places = dataModules(grid);
    const total = Math.floor(places.length / 8);
    const room = total - BLOCKS[version - 1]! * CHECK_BYTES[version - 1]!;
    if (bytes.length * 8 + 4 + (version < 10 ? 8 : 16) > room * 8) continue;
    const words = codewords(bytes, version, total);
    let best: { score: number; modules: boolean[][] } | undefined;
    QR_MASKS.forEach((masked, mask) => {
      const modules = grid.map((row) => row.map((v) => v === true));
      writeFormat((r, c, dark) => {
        modules[r]![c] = dark;
      }, size, mask);
      places.forEach(([r, c], i) => {
        const bit = i < total * 8 && ((words[i >> 3]! >> (7 - (i & 7))) & 1) === 1;
        modules[r]![c] = bit !== masked(r, c);
      });
      const score = penalty(modules);
      if (!best || score < best.score) best = { score, modules };
    });
    return best?.modules;
  }
  return undefined;
}

/** One SVG path over all dark modules, moved by the quiet zone. */
export function qrPath(modules: boolean[][], margin: number): string {
  let d = '';
  modules.forEach((row, r) => {
    for (let c = 0; c < row.length; c++) {
      if (!row[c]) continue;
      const start = c;
      while (row[c + 1]) c++;
      d += `M${start + margin} ${r + margin}h${c - start + 1}v1H${start + margin}z`;
    }
  });
  return d;
}
