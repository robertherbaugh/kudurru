// The QR encoder read back by an independent path: the test knows the layout of
// ISO/IEC 18004 from the picture alone, checks the Reed-Solomon syndromes of
// every block and decodes the bytes. A camera needs all of that to be right.
import { describe, expect, it } from 'vitest';
import { SAMPLE_BUNDLE } from '../mocks/devices';
import { QR_MASKS, QR_MAX_VERSION, qrCode, qrPath } from './qr';

/** Blocks and check bytes per block at level L, for the versions the test reads. */
const LAYOUT: Record<number, [blocks: number, check: number]> = { 1: [1, 7], 2: [1, 10], 5: [1, 26], 7: [2, 20], 10: [4, 18], 14: [4, 30], 16: [6, 24], 40: [25, 30] };
const ALIGNMENT: Record<number, number[]> = { 1: [], 2: [6, 18], 5: [6, 30], 7: [6, 22, 38], 10: [6, 28, 50], 14: [6, 26, 46, 66], 16: [6, 26, 50, 74], 40: [6, 30, 58, 86, 114, 142, 170] };

function times2(x: number): number {
  return x & 0x80 ? ((x << 1) ^ 0x11d) & 0xff : x << 1;
}

function gfMultiply(a: number, b: number): number {
  let out = 0;
  for (let x = a, y = b; y; y >>= 1, x = times2(x)) if (y & 1) out ^= x;
  return out;
}

/** The value of a block as a polynomial at each root of the generator: all zero for an intact block. */
function syndromes(block: number[], check: number): number[] {
  const out: number[] = [];
  for (let i = 0, root = 1; i < check; i++, root = times2(root)) out.push(block.reduce((sum, b) => gfMultiply(sum, root) ^ b, 0));
  return out;
}

function reserved(version: number, r: number, c: number): boolean {
  const size = version * 4 + 17;
  if (r === 6 || c === 6) return true;
  if ((r < 9 && c < 9) || (r < 9 && c >= size - 8) || (r >= size - 8 && c < 9)) return true;
  if (version >= 7 && ((r < 6 && c >= size - 11) || (c < 6 && r >= size - 11))) return true;
  const centers = ALIGNMENT[version]!;
  for (const y of centers) for (const x of centers) {
    if ((y === 6 && (x === 6 || x === size - 7)) || (y === size - 7 && x === 6)) continue;
    if (Math.abs(r - y) <= 2 && Math.abs(c - x) <= 2) return true;
  }
  return false;
}

function read(m: boolean[][]): { version: number; mask: number; text: string; intact: boolean } {
  const size = m.length;
  const version = (size - 17) / 4;
  // The format beside the finder pattern: bits 14 to 0, from column 0 and then up.
  const bits = [m[8]![0], m[8]![1], m[8]![2], m[8]![3], m[8]![4], m[8]![5], m[8]![7], m[8]![8], m[7]![8], m[5]![8], m[4]![8], m[3]![8], m[2]![8], m[1]![8], m[0]![8]];
  const format = bits.reduce((n, b) => (n << 1) | (b ? 1 : 0), 0) ^ 0x5412;
  expect(format >> 13, 'error correction level L').toBe(1);
  const mask = (format >> 10) & 7;

  const stream: number[] = [];
  let up = true;
  for (let right = size - 1; right > 0; right -= 2) {
    if (right === 6) right--;
    for (let i = 0; i < size; i++) {
      const r = up ? size - 1 - i : i;
      for (const c of [right, right - 1]) if (!reserved(version, r, c)) stream.push(m[r]![c] !== QR_MASKS[mask]!(r, c) ? 1 : 0);
    }
    up = !up;
  }
  const bytes: number[] = [];
  for (let i = 0; i + 8 <= stream.length; i += 8) bytes.push(stream.slice(i, i + 8).reduce((n, b) => (n << 1) | b, 0));

  const [blocks, check] = LAYOUT[version]!;
  const room = bytes.length - blocks * check;
  const short = Math.floor(room / blocks);
  const firstLonger = blocks - (room % blocks);
  const data: number[][] = Array.from({ length: blocks }, () => []);
  let at = 0;
  for (let i = 0; i <= short; i++) for (let b = 0; b < blocks; b++) if (i < short || b >= firstLonger) data[b]!.push(bytes[at++]!);
  const checks: number[][] = Array.from({ length: blocks }, () => []);
  for (let i = 0; i < check; i++) for (let b = 0; b < blocks; b++) checks[b]!.push(bytes[at++]!);
  const intact = data.every((d, b) => syndromes([...d, ...checks[b]!], check).every((s) => s === 0));

  const flat = data.flat().map((b) => b.toString(2).padStart(8, '0')).join('');
  expect(flat.slice(0, 4), 'byte mode').toBe('0100');
  const lengthBits = version < 10 ? 8 : 16;
  const n = parseInt(flat.slice(4, 4 + lengthBits), 2);
  const text = Uint8Array.from({ length: n }, (_, i) => parseInt(flat.slice(4 + lengthBits + i * 8, 12 + lengthBits + i * 8), 2));
  return { version, mask, text: new TextDecoder().decode(text), intact };
}

describe('qrCode', () => {
  it.each([
    ['one character', 'a', 1],
    ['a name with other letters', 'Zürich ☕', 1],
    ['two columns of alignment patterns', 'x'.repeat(100), 5],
    ['a version with its own number in the picture', 'y'.repeat(150), 7],
    ['a two-byte length', 'z'.repeat(260), 10],
    ['many blocks', 'w'.repeat(450), 14],
    ['the longest text', 'v'.repeat(2953), 40],
  ])('is readable: %s', (_name, text, version) => {
    const m = qrCode(text)!;
    expect(read(m)).toMatchObject({ version, text, intact: true });
  });

  it('holds an enrollment link', () => {
    const link = `kudurru-agent://enroll#${SAMPLE_BUNDLE}`;
    const m = qrCode(link)!;
    if (LAYOUT[(m.length - 17) / 4]) expect(read(m)).toMatchObject({ text: link, intact: true });
    // Coarse enough for a phone in front of a screen.
    expect(m.length).toBeLessThanOrEqual(QR_MAX_VERSION * 2 + 17);
  });

  it('has the three finder patterns with their light border, and the dark module', () => {
    const m = qrCode('kudurru')!;
    const size = m.length;
    for (const [r, c] of [[0, 0], [0, size - 7], [size - 7, 0]] as const) {
      const ring = m.slice(r, r + 7).map((row) => row.slice(c, c + 7).map((d) => (d ? '#' : '.')).join(''));
      expect(ring).toEqual(['#######', '#.....#', '#.###.#', '#.###.#', '#.###.#', '#.....#', '#######']);
    }
    expect(m[7]!.slice(0, 8).every((d) => !d)).toBe(true);
    expect(m[size - 8]![8]).toBe(true);
  });

  it('gives nothing for a text that no code can hold', () => {
    expect(qrCode('v'.repeat(2954))).toBeUndefined();
  });

  it('draws every dark module once, moved by the border', () => {
    expect(qrPath([[true, true, false, true], [false, true, false, false]], 4)).toBe('M4 4h2v1H4zM7 4h1v1H7zM5 5h1v1H5z');
  });
});
