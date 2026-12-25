// Loopback ports for nodes whose listener addresses are written to a file
// before the process binds them. Listening on port 0 and closing again races:
// until the node binds the port, the kernel may give the same number to another
// Playwright worker, another node or an outgoing connection. The Go side of the
// same idea is internal/testutil/testport.
//
// Ports come from a window outside the kernel's ephemeral range, split into
// blocks. A process owns a block while it listens on the block's first port
// (the guard), so no two workers, or two suites on one machine, share a block.
// The kernel drops the guard with the process: there are no stale lock files.
import dgram from 'node:dgram';
import fs from 'node:fs';
import net from 'node:net';

const HOST = '127.0.0.1';
/** The lowest port handed out; fixed test ports lie below it. */
const FLOOR = 20_000;
const BLOCK = 50;
/** The smallest usable window outside the ephemeral range. */
const MIN_WINDOW = 1000;

export interface PortWindow { lo: number; hi: number }

/** The kernel's ephemeral range: the Linux sysctl, else the IANA range (macOS, BSD). */
function ephemeralRange(): PortWindow {
  if (process.platform !== 'linux') return { lo: 49_152, hi: 65_535 };
  try {
    const [lo, hi] = fs.readFileSync('/proc/sys/net/ipv4/ip_local_port_range', 'utf8').trim().split(/\s+/).map(Number);
    if (lo && hi) return { lo, hi };
  } catch { /* The Linux default. */ }
  return { lo: 32_768, hi: 60_999 };
}

/** The window below the ephemeral range, else the one above it, else a fixed one. */
export function portWindow(ephemeral: PortWindow = ephemeralRange()): PortWindow {
  if (ephemeral.lo - FLOOR >= MIN_WINDOW) return { lo: FLOOR, hi: ephemeral.lo - 1 };
  if (65_535 - ephemeral.hi >= MIN_WINDOW) return { lo: Math.max(ephemeral.hi + 1, FLOOR), hi: 65_535 };
  return { lo: FLOOR, hi: FLOOR + 9999 };
}

/** Listens on the port; null when something else holds it. */
function listen(port: number): Promise<net.Server | null> {
  return new Promise((resolve, reject) => {
    const srv = net.createServer((socket) => socket.destroy());
    srv.once('error', (err: NodeJS.ErrnoException) => {
      if (err.code === 'EADDRINUSE') resolve(null);
      else reject(err);
    });
    srv.listen({ port, host: HOST, exclusive: true }, () => resolve(srv));
  });
}

const close = (srv: net.Server) => new Promise<void>((resolve) => { srv.close(() => resolve()); });

/** Whether both TCP and UDP can bind the port right now. */
async function bindable(port: number): Promise<boolean> {
  const tcp = await listen(port);
  if (!tcp) return false;
  await close(tcp);
  return new Promise((resolve) => {
    const udp = dgram.createSocket('udp4');
    udp.once('error', () => udp.close(() => resolve(false)));
    udp.bind(port, HOST, () => udp.close(() => resolve(true)));
  });
}

/** Hands out each port of the blocks it claims once. */
export class PortAllocator {
  private readonly blocks: number;
  private readonly guards: net.Server[] = [];
  private cursor: number;
  private tried = 0;
  private free: number[] = [];
  private turn: Promise<unknown> = Promise.resolve();

  constructor(private readonly window: PortWindow = portWindow()) {
    this.blocks = Math.floor((window.hi - window.lo + 1) / BLOCK);
    this.cursor = Math.floor(Math.random() * this.blocks);
  }

  /** A port free for TCP and UDP that no other allocator hands out while this process lives. */
  next(): Promise<number> {
    // One at a time: concurrent callers must not claim a block each.
    const port = this.turn.then(() => this.take());
    this.turn = port.catch(() => undefined);
    return port;
  }

  /** Gives the blocks up. A worker process keeps its blocks until it exits. */
  async release(): Promise<void> {
    this.free = [];
    await Promise.all(this.guards.splice(0).map(close));
  }

  private async take(): Promise<number> {
    for (;;) {
      const port = this.free.shift();
      if (port === undefined) await this.claim();
      else if (await bindable(port)) return port;
    }
  }

  private async claim(): Promise<void> {
    while (this.tried < this.blocks) {
      this.tried++;
      const first = this.window.lo + (this.cursor++ % this.blocks) * BLOCK;
      const guard = await listen(first);
      if (!guard) continue;
      guard.unref(); // The guard must not keep the worker alive.
      this.guards.push(guard);
      this.free = Array.from({ length: BLOCK - 1 }, (_, i) => first + 1 + i);
      return;
    }
    throw new Error(`no free port block in ${this.window.lo}-${this.window.hi}`);
  }
}

const ports = new PortAllocator();

/** A loopback port free for TCP and UDP, reserved for this process until it exits. */
export function freePort(): Promise<number> {
  return ports.next();
}
