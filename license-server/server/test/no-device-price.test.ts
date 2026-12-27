// Managed devices have no list price (dev-docs/device-agent.md 10.1): the
// fee per device is typed for each Order Form and starts empty. This keeps
// one from coming in by the side door: the price list knows nothing about
// devices, no default of a form fills the fee in, and no file of the portal
// writes an amount beside the word. The website's half, with the same
// patterns, is website/test/pricing.test.ts; it also reads the documents.
import { describe, expect, test } from 'bun:test';
import { readdirSync, readFileSync } from 'node:fs';
import { join } from 'node:path';
import { BUSINESS_EDITIONS, type BusinessEdition } from '../../shared/catalog';
import { todayUtc } from '../../shared/dates';
import { composedAnnualCents, defaultOrderFormTerms, withTermDefaults } from '../../shared/orderForms';
import * as pricing from '../../shared/pricing';

const ROOT = join(import.meta.dir, '..', '..');
const AMOUNT = String.raw`(?:(?:\$|€|£|\bUSD\b|\bEUR\b)\s?\d+(?:[.,]\d+)*|\b\d+(?:[.,]\d+)*\s?(?:USD|EUR|dollars?|euros?|cents?)\b)`;
const WORD = String.raw`\b(?:devices?|laptops?|desktops?)\b`;
/** An amount and the word in one sentence, at most 60 characters apart. */
const PRICED = [new RegExp(`${AMOUNT}[^.\\n]{0,60}${WORD}`, 'i'), new RegExp(`${WORD}[^.\\n]{0,60}${AMOUNT}`, 'i')];
const isPriced = (text: string): boolean => PRICED.some((p) => p.test(text));
/** The lines of a file; Markdown wraps a sentence over several, so those are put together again. */
const linesOf = (file: string, text: string): string[] => (file.endsWith('.md') ? text.replace(/\n(?=[ \t]*[^\s|#>*-])/g, ' ') : text).split('\n');

/** Every text file of the portal that a person wrote. */
function sources(): string[] {
  const files = ['shared', 'server', 'ui', 'e2e', 'docs', 'deploy']
    .flatMap((dir) => (readdirSync(join(ROOT, dir), { recursive: true }) as string[]).map((f) => join(dir, f)))
    .filter((f) => /\.(?:ts|tsx|md|sql|html|css|ya?ml)$/.test(f) && !/(?:^|\/)(?:node_modules|dist|test-results|playwright-report)\//.test(f));
  return [...files, 'README.md'];
}

describe('no price for managed devices', () => {
  test('the price list has none', () => {
    const keys = (v: unknown): string[] => (v && typeof v === 'object' ? Object.entries(v).flatMap(([k, x]) => [k, ...keys(x)]) : []);
    expect(Object.keys(pricing).filter((name) => /device/i.test(name))).toEqual([]);
    expect(keys({ ...pricing }).filter((name) => /device/i.test(name))).toEqual([]);
    for (const edition of Object.keys(BUSINESS_EDITIONS) as BusinessEdition[]) {
      expect(Object.keys(pricing.listPrice(edition, 5)!).sort()).toEqual(['annualCents', 'discounted', 'perNodeCents', 'platformCents']);
    }
  });

  test('a new form starts without the fee, whoever asks for how many devices', () => {
    for (const edition of Object.keys(BUSINESS_EDITIONS) as BusinessEdition[]) {
      for (const devices of [undefined, null, 0, 1, 40, 100_000]) {
        const terms = defaultOrderFormTerms({ edition, nodes: 5, devices, customerLegalName: 'Example GmbH', contact: 'a@b.example', today: todayUtc() });
        expect(terms.perDeviceFeeCents).toBeNull();
        expect(terms.annualFeeCents).toBe(pricing.listPrice(edition, 5)!.annualCents);
        // No sum is offered while the fee is missing.
        expect(composedAnnualCents(terms)).toBe(terms.devices > 0 ? null : terms.annualFeeCents);
        const { perDeviceFeeCents: _fee, ...older } = terms;
        expect(withTermDefaults(older).perDeviceFeeCents).toBeNull();
      }
    }
  });

  test('no file of the portal writes an amount beside the word', () => {
    // The patterns find what they are for. Each sample is put together here, so that this file passes too.
    const five = String(5);
    const half = `${five}.5`;
    for (const sample of [`$${five} per device`, `Devices cost $${five}`, `a device is USD ${five}`, `${five} dollars per laptop`, `each desktop is ${half} EUR`, `Managed devices cost\n$${five} a year`]) {
      expect({ sample, found: linesOf('sample.md', sample).some(isPriced) }).toEqual({ sample, found: true });
    }
    expect(isPriced(`Nodes are $${five}. Managed devices are quoted.`)).toBe(false);
    const files = sources();
    expect(files.length).toBeGreaterThan(200);
    const hits = files.flatMap((f) =>
      linesOf(f, readFileSync(join(ROOT, f), 'utf8'))
        .filter(isPriced)
        .map((line) => `${f}: ${line.trim()}`),
    );
    expect(hits).toEqual([]);
  });
});
