import { describe, expect, test } from "bun:test";
import { readdir, readFile } from "node:fs/promises";
import { join } from "node:path";
import * as content from "../src/content.ts";
import * as pricing from "../src/pricing.ts";
import { annualPrice, pricingState, usd } from "../src/pricing.ts";

describe("annual commercial pricing", () => {
  test.each([
    [1, 198, 798], [3, 396, 1396], [5, 594, 1994], [10, 1089, 3489],
    [24, 2475, 7675], [25, 2326.5, 7226.5], [49, 4464.9, 13684.9],
  ])("quotes %i nodes for both editions", (nodes, core, enterprise) => {
    expect(annualPrice("core", nodes!)?.total).toBe(core);
    expect(annualPrice("enterprise", nodes!)?.total).toBe(enterprise);
  });

  test("discounts node fees only, leaving the platform fee unchanged", () => {
    expect(annualPrice("enterprise", 25)).toEqual({
      platform: 499, perNode: 269.1, nodeFee: 6727.5, total: 7226.5, discounted: true,
    });
    expect(annualPrice("core", 24)?.discounted).toBe(false);
  });

  test("requires individual quotes from 50 nodes and rejects invalid counts", () => {
    for (const nodes of [50, 51, 1000, 0, -1, 1.5, NaN, Infinity, Number.MAX_SAFE_INTEGER + 1]) {
      expect(annualPrice("core", nodes)).toBeNull();
      expect(annualPrice("enterprise", nodes)).toBeNull();
    }
  });

  test("formats annual totals and monthly equivalents in USD", () => {
    expect(usd(1994)).toBe("$1,994");
    expect(usd(7226.5)).toBe("$7,226.50");
    expect(usd(1994 / 12, true)).toBe("$166.17");
  });
});

describe("calculator presentation", () => {
  test("switches editions with the same node count", () => {
    expect(pricingState("enterprise", 5)).toEqual({
      kind: "price", platform: "$499", nodeLabel: "5 × $299 per node", nodeFee: "$1,495", total: "$1,994",
      message: "Equivalent to $166.17/month, billed annually.",
    });
    expect(pricingState("core", 5)).toEqual({
      kind: "price", platform: "$99", nodeLabel: "5 × $99 per node", nodeFee: "$495", total: "$594",
      message: "Equivalent to $49.50/month, billed annually.",
    });
  });

  test("explains the discounted node fee and unchanged platform fee", () => {
    expect(pricingState("enterprise", 25)).toEqual({
      kind: "price", platform: "$499", nodeLabel: "25 × $269.10 per node (10% off)", nodeFee: "$6,727.50", total: "$7,226.50",
      message: "Equivalent to $602.21/month, billed annually. Includes 10% off node fees; the platform fee is unchanged.",
    });
  });

  test("replaces amounts with an individual quote at 50 or more nodes", () => {
    for (const nodes of [50, 100]) {
      expect(pricingState("enterprise", nodes)).toEqual({
        kind: "quote", total: "Let’s size it together",
        message: "Deployments of 50 or more nodes are quoted individually. Contact us for volume pricing.",
      });
    }
  });

  test("rejects empty, nonnumeric, fractional, nonpositive and unsafe counts", () => {
    // Empty fields and native number-input errors arrive as NaN.
    for (const nodes of [NaN, Infinity, -1, 0, 1.5, Number.MAX_SAFE_INTEGER + 1]) {
      expect(pricingState("core", nodes)).toEqual({
        kind: "invalid", message: "Enter a whole number of production nodes, 1 or more.",
      });
    }
  });

  test("returns to a valid price after invalid and quote states", () => {
    for (const nodes of [NaN, 5, 50, 5]) {
      const state = pricingState("core", nodes);
      if (nodes === 5) {
        expect(state).toMatchObject({ kind: "price", total: "$594", nodeFee: "$495" });
        expect(state.message).toBe("Equivalent to $49.50/month, billed annually.");
      } else {
        expect(state.kind).toBe(Number.isNaN(nodes) ? "invalid" : "quote");
        expect(state).not.toHaveProperty("nodeFee");
      }
    }
  });
});

// Managed devices are quoted, so no amount for one may be on the site or in
// the documents that explain their license. The license portal's half of this
// check is license-server/server/test/no-device-price.test.ts; both use the
// same patterns.
describe("managed devices have no list price", () => {
  const root = join(import.meta.dir, "..", "..");
  const AMOUNT = String.raw`(?:(?:\$|€|£|\bUSD\b|\bEUR\b)\s?\d+(?:[.,]\d+)*|\b\d+(?:[.,]\d+)*\s?(?:USD|EUR|dollars?|euros?|cents?)\b)`;
  const WORD = String.raw`\b(?:devices?|laptops?|desktops?)\b`;
  /** An amount and the word in one sentence, at most 60 characters apart. */
  const priced = [new RegExp(`${AMOUNT}[^.\\n]{0,60}${WORD}`, "i"), new RegExp(`${WORD}[^.\\n]{0,60}${AMOUNT}`, "i")];
  const isPriced = (text: string) => priced.some((pattern) => pattern.test(text));
  /** The lines of a file; Markdown wraps a sentence over several, so those are put together again. */
  const linesOf = (file: string, text: string) => (file.endsWith(".md") ? text.replace(/\n(?=[ \t]*[^\s|#>*-])/g, " ") : text).split("\n");
  const readIfThere = async (dir: string) => readdir(join(root, dir), { recursive: true }).catch(() => [] as string[]);

  test("neither the prices nor the calculator know about them", () => {
    const names = (value: unknown): string[] => (value && typeof value === "object" ? Object.entries(value).flatMap(([key, inner]) => [key, ...names(inner)]) : []);
    expect(Object.keys(pricing).filter((name) => /device/i.test(name))).toEqual([]);
    expect(names({ plans: content.COMMERCIAL_PLANS, volume: content.VOLUME_PRICING, price: annualPrice("enterprise", 5) }).filter((name) => /device/i.test(name))).toEqual([]);
  });

  test("no source of the site and no document about them writes an amount beside the word", async () => {
    // Put together here, so that this file does not hold what it looks for.
    const five = String(5);
    for (const sample of [`$${five} per device`, `Devices from $${five}`, `USD ${five} a laptop`, `${five} dollars for each managed device`, `each desktop is ${five}.50 EUR`, `Managed devices cost\n$${five} a year`, `it is $${five} a year for a\n  device`]) {
      expect({ sample, found: linesOf("sample.md", sample).some(isPriced) }).toEqual({ sample, found: true });
    }
    expect(linesOf("sample.md", `| Enterprise | $${five} |\n| Managed devices | Quoted |`).some(isPriced)).toBe(false);
    expect(isPriced(`Nodes are $${five}. Managed devices are quoted.`)).toBe(false);
    const files = [
      ...(await readdir(join(root, "website", "src"), { recursive: true })).filter((file) => /\.(?:ts|css|html|md)$/.test(file)).map((file) => join("website", "src", file)),
      "docs/enterprise.md",
      "docs/architecture/licensing.md",
      "docs/guide/dashboard/license.md",
      "LICENSING.md",
      // The guides and the design of managed devices.
      ...(await readIfThere("docs/guide/devices")).filter((file) => file.endsWith(".md")).map((file) => join("docs/guide/devices", file)),
      ...(await readIfThere("docs/deploy")).filter((file) => file.startsWith("device")).map((file) => join("docs/deploy", file)),
      ...(await readIfThere("docs/architecture")).filter((file) => file.startsWith("device")).map((file) => join("docs/architecture", file)),
      ...(await readIfThere("dev-docs/architecture")).filter((file) => file.startsWith("device")).map((file) => join("dev-docs/architecture", file)),
      ...(await readIfThere("dev-docs")).filter((file) => file.startsWith("device-agent")).map((file) => join("dev-docs", file)),
    ];
    expect(files.length).toBeGreaterThan(15);
    const hits: string[] = [];
    for (const file of files) for (const line of linesOf(file, await readFile(join(root, file), "utf8"))) if (isPriced(line)) hits.push(`${file}: ${line.trim()}`);
    expect(hits).toEqual([]);
  });

  test("the free number is the one every node uses", async () => {
    const source = await readFile(join(root, "internal", "license", "license.go"), "utf8");
    expect(/^const PersonalDevices = (\d+)$/m.exec(source)?.[1]).toBe(String(content.LICENSE_FREE_DEVICES));
  });
});
