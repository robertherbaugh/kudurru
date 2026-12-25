import net from 'node:net';
import { afterEach, describe, expect, test } from 'vitest';
import { PortAllocator, portWindow, type PortWindow } from '../../e2e/support/ports';

describe('e2e port allocation', () => {
  const open: PortAllocator[] = [];
  const allocator = (window?: PortWindow) => {
    const a = new PortAllocator(window);
    open.push(a);
    return a;
  };
  afterEach(async () => { await Promise.all(open.splice(0).map((a) => a.release())); });
  const take = (a: PortAllocator, n: number) => Promise.all(Array.from({ length: n }, () => a.next()));

  test('the window avoids the ephemeral range', () => {
    expect(portWindow({ lo: 32_768, hi: 60_999 })).toEqual({ lo: 20_000, hi: 32_767 });
    expect(portWindow({ lo: 49_152, hi: 65_535 })).toEqual({ lo: 20_000, hi: 49_151 });
    expect(portWindow({ lo: 10_000, hi: 60_999 })).toEqual({ lo: 61_000, hi: 65_535 });
    expect(portWindow({ lo: 1024, hi: 65_535 })).toEqual({ lo: 20_000, hi: 29_999 });
  });

  test('two allocators on the same window never hand out the same port', async () => {
    // Both walk the same few blocks, and 60 ports need a second block each.
    const { lo } = portWindow();
    const window = { lo, hi: lo + 999 };
    const [a, b] = await Promise.all([take(allocator(window), 60), take(allocator(window), 60)]);
    expect(new Set([...a, ...b]).size).toBe(120);
    expect([...a, ...b].every((port) => port >= window.lo && port <= window.hi)).toBe(true);
  });

  test('a port another process holds is skipped', async () => {
    const a = allocator();
    const first = await a.next();
    const srv = net.createServer();
    await new Promise<void>((resolve) => { srv.listen(first + 1, '127.0.0.1', resolve); });
    try {
      expect(await a.next()).toBeGreaterThan(first + 1);
    } finally { await new Promise((resolve) => { srv.close(resolve); }); }
  });

  test('a window without a free block is an error', async () => {
    const { lo } = portWindow();
    const window = { lo, hi: lo + 49 };
    const a = allocator(window);
    await a.next();
    await expect(allocator(window).next()).rejects.toThrow('no free port block');
  });
});
