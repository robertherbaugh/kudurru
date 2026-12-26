import { describe, expect, test } from "bun:test";
import {
  BUSINESS_SENT,
  BUSINESS_SUBJECT,
  businessBody,
  businessPayload,
  businessURL,
  mailto,
  numberText,
  personalPayload,
  requestURL,
  sendBusiness,
  sendPersonal,
  validate,
  type Fields,
} from "../src/client/license.ts";

const personal: Fields = {
  kind: "personal", name: "Homelab Hank", email: "hank@example.org", use: "DNS for my home network",
  company: "", nodes: "", devices: "", edition: "core", noncommercial: true, website: "",
};
const business: Fields = {
  kind: "business", name: "Ada Admin", email: "ada@example.com", use: "OIDC and the audit trail, by January",
  company: "Example GmbH", nodes: "12", devices: "", edition: "enterprise", noncommercial: false, website: "",
};

const reply = (status: number, body?: unknown, headers: Record<string, string> = {}) =>
  (async () => new Response(body === undefined ? null : JSON.stringify(body), { status, headers })) as unknown as typeof fetch;

describe("validate", () => {
  test("accepts a complete personal request and a complete business request", () => {
    expect(validate(personal)).toEqual([]);
    expect(validate(business)).toEqual([]);
  });

  test("a personal request needs a name, an address, a use and the non-commercial confirmation", () => {
    expect(validate({ ...personal, name: " ", email: "nope", use: "", noncommercial: false })).toEqual([
      "Enter your name.",
      "Enter a valid email address.",
      "Say what you run kudurru for.",
      "Agree and certify that the key is only for eligible community use.",
    ]);
  });

  test("a personal request has no node count: a personal key always covers the personal maximum", () => {
    expect(validate({ ...personal, nodes: "" })).toEqual([]);
    expect(validate({ ...personal, nodes: "50" })).toEqual([]);
  });

  test("a business request needs the business and a whole number of nodes", () => {
    expect(validate({ ...business, company: "" })).toContain("Enter the name of your business or organization.");
    for (const nodes of ["", "0", "-2", "1.5", "many", "10001"]) {
      expect(validate({ ...business, nodes })).toContain("Enter the number of nodes, a whole number of 1 or more.");
    }
    expect(validate({ ...business, use: "", noncommercial: false })).toEqual([]);
  });

  test("the number of laptops and desktops is optional: empty and 0 pass, anything but a whole number up to the server's limit does not", () => {
    for (const devices of ["", " ", "0", "40", "100000"]) expect(validate({ ...business, devices })).toEqual([]);
    for (const devices of ["-1", "1.5", "many", "100001"]) {
      expect(validate({ ...business, devices })).toEqual(["Enter how many laptops and desktops to manage, a whole number up to 100000, or leave it empty."]);
    }
    // A personal key has a fixed number, so the form does not ask.
    expect(validate({ ...personal, devices: "250" })).toEqual([]);
    expect(personalPayload({ ...personal, devices: "250" })).not.toHaveProperty("devices");
  });

  test("text the browser cannot read as a number is refused, not taken for an empty answer", () => {
    // A number field reports "" for "40-50" and says so in validity.badInput.
    const typed = numberText({ value: "", validity: { badInput: true } });
    expect(validate({ ...business, devices: typed })).toEqual(["Enter how many laptops and desktops to manage, a whole number up to 100000, or leave it empty."]);
    expect(validate({ ...business, nodes: typed })).toEqual(["Enter the number of nodes, a whole number of 1 or more."]);
    expect(numberText({ value: "40", validity: { badInput: false } })).toBe("40");
    expect(numberText({ value: "", validity: { badInput: false } })).toBe("");
    expect(numberText(null)).toBe("");
  });

  test("only business requests require a valid commercial edition", () => {
    for (const edition of ["core", "enterprise"] as const) {
      expect(validate({ ...business, edition })).toEqual([]);
    }
    for (const edition of ["", "invalid", "toString", "constructor", "__proto__"]) {
      expect(validate({ ...business, edition: edition as Fields["edition"] })).toEqual(["Choose an edition."]);
      expect(validate({ ...personal, edition: edition as Fields["edition"] })).toEqual([]);
    }
  });

  test("limits match the license server's: name 200, address 254, use 1000", () => {
    expect(validate({ ...personal, name: "x".repeat(201) })).toHaveLength(1);
    expect(validate({ ...personal, name: "x".repeat(200) })).toEqual([]);
    expect(validate({ ...personal, email: `${"a".repeat(250)}@b.co` })).toHaveLength(1);
    expect(validate({ ...personal, use: "x".repeat(1001) })).toHaveLength(1);
    expect(validate({ ...personal, use: "x".repeat(1000) })).toEqual([]);
  });
});

describe("the personal request", () => {
  test("sends the server's fields and the ticked certification", () => {
    expect(personalPayload({ ...personal, name: "  Homelab Hank ", use: " DNS " })).toEqual({
      name: "Homelab Hank", email: "hank@example.org", use: "DNS", noncommercial: true, website: "",
    });
  });

  test("posts to the server's path below its origin, whatever path the origin was given with", () => {
    expect(requestURL("https://licenses.kudurru.io")).toBe("https://licenses.kudurru.io/api/v1/public/key-requests");
    expect(requestURL("https://licenses.kudurru.io/")).toBe("https://licenses.kudurru.io/api/v1/public/key-requests");
  });

  test("a 202 says to check the inbox", async () => {
    let sent: { url: string; init: RequestInit } | undefined;
    const f = (async (url: string, init: RequestInit) => {
      sent = { url, init };
      return new Response(JSON.stringify({ status: "sent" }), { status: 202 });
    }) as unknown as typeof fetch;
    const out = await sendPersonal("https://licenses.kudurru.io/api/v1/public/key-requests", personal, f);
    expect(out.ok).toBe(true);
    expect(out.message).toContain("Check your inbox");
    // Personal keys are approved by an administrator: the text says so, and does not promise a key on confirmation.
    expect(out.message).toContain("we review the request and email your key once it is approved");
    expect(out.message).not.toContain("arrives by email after you confirm");
    expect(sent?.init.method).toBe("POST");
    expect((sent?.init.headers as Record<string, string>)["Content-Type"]).toBe("application/json");
    expect(sent?.init.credentials).toBe("omit");
    expect(JSON.parse(String(sent?.init.body))).toEqual({ name: "Homelab Hank", email: "hank@example.org", use: "DNS for my home network", noncommercial: true, website: "" });
  });

  test("a 400 names the fields the server refused", async () => {
    const out = await sendPersonal("u", personal, reply(400, { error: { key: "invalid", message: "check them", fields: ["email", "use", "bogus"] } }));
    expect(out).toMatchObject({ ok: false });
    expect(out.fallback).toBeUndefined();
    expect(out.message).toContain("your email address, what you run it for");
    expect(out.message).toContain("check them");
  });

  test("a 400 about the certification names the checkbox", async () => {
    const out = await sendPersonal("u", personal, reply(400, { error: { key: "invalid", message: "certify", fields: ["noncommercial"] } }));
    expect(out.message).toContain("the non-commercial certification");
  });

  test("a 429 says when to try again", async () => {
    expect((await sendPersonal("u", personal, reply(429, { error: { key: "rate_limited" } }, { "Retry-After": "45" }))).message).toContain("45 seconds");
    expect((await sendPersonal("u", personal, reply(429, undefined, { "Retry-After": "600" }))).message).toContain("10 minutes");
    expect((await sendPersonal("u", personal, reply(429))).message).toContain("a few minutes");
  });

  test("a server that is down, unconfigured or unreachable sends the visitor to email", async () => {
    for (const f of [reply(503, { error: { key: "unavailable", message: "no mail" } }), reply(500), (async () => { throw new TypeError("Failed to fetch"); }) as unknown as typeof fetch]) {
      const out = await sendPersonal("u", personal, f);
      expect(out).toMatchObject({ ok: false, fallback: true });
    }
  });
});

describe("the business request", () => {
  test("sends the server's fields: nodes as a number, details trimmed", () => {
    expect(businessPayload({ ...business, name: " Ada Admin ", company: " Example GmbH ", use: "  OIDC  " })).toEqual({
      name: "Ada Admin", email: "ada@example.com", company: "Example GmbH", edition: "enterprise", nodes: 12, details: "OIDC", website: "",
    });
  });

  test("sends the devices as a number when they are answered, and leaves them out when not", () => {
    expect(businessPayload({ ...business, devices: " 40 " })).toMatchObject({ nodes: 12, devices: 40 });
    expect(businessPayload({ ...business, devices: "0" }).devices).toBe(0);
    expect(businessPayload(business)).not.toHaveProperty("devices");
    // The mail that stands in for the server says the same.
    expect(businessBody({ ...business, devices: "40" })).toContain("Nodes: 12\nDevices: 40\n");
    expect(businessBody(business)).not.toContain("Devices");
  });

  test("a refusal of the number is named", async () => {
    const out = await sendBusiness("u", { ...business, devices: "40" }, reply(400, { error: { key: "invalid", message: "check it", fields: ["devices"] } }));
    expect(out.message).toContain("the number of laptops and desktops");
  });

  test("posts to the server's business path below its origin", () => {
    expect(businessURL("https://licenses.kudurru.io/")).toBe("https://licenses.kudurru.io/api/v1/public/business-requests");
  });

  test("a 202 says we have it and reply by email", async () => {
    let sent: { url: string; init: RequestInit } | undefined;
    const f = (async (url: string, init: RequestInit) => {
      sent = { url, init };
      return new Response(JSON.stringify({ status: "sent" }), { status: 202 });
    }) as unknown as typeof fetch;
    const out = await sendBusiness("https://licenses.kudurru.io/api/v1/public/business-requests", business, f);
    expect(out).toEqual({ ok: true, message: BUSINESS_SENT });
    expect(sent?.url).toBe("https://licenses.kudurru.io/api/v1/public/business-requests");
    expect(sent?.init.credentials).toBe("omit");
    expect(JSON.parse(String(sent?.init.body))).toEqual(businessPayload(business));
  });

  test("a 400 names the business fields the server refused", async () => {
    const out = await sendBusiness("u", business, reply(400, { error: { key: "invalid", message: "check them", fields: ["company", "nodes"] } }));
    expect(out.message).toContain("the business name, the number of nodes");
  });

  test("a server that is down or unreachable falls back to email", async () => {
    for (const f of [reply(503, { error: { key: "unavailable" } }), reply(500), (async () => { throw new TypeError("Failed to fetch"); }) as unknown as typeof fetch]) {
      expect(await sendBusiness("u", business, f)).toMatchObject({ ok: false, fallback: true });
    }
  });

  test("puts every field in the mail body, nothing else", () => {
    expect(businessBody(business)).toBe(
      "Name: Ada Admin\nBusiness: Example GmbH\nEmail: ada@example.com\nEdition: Enterprise\nNodes: 12\n\nDetails:\nOIDC and the audit trail, by January",
    );
    expect(businessBody({ ...business, edition: "core", use: "" })).toBe("Name: Ada Admin\nBusiness: Example GmbH\nEmail: ada@example.com\nEdition: Commercial Core\nNodes: 12");
  });

  test("opens hello@kudurru.io with the subject Business License", () => {
    const url = mailto(BUSINESS_SUBJECT, businessBody(business));
    expect(url.startsWith("mailto:hello@kudurru.io?subject=Business%20License&body=")).toBe(true);
    const params = new URL(url).searchParams;
    expect(params.get("subject")).toBe("Business License");
    expect(params.get("body")).toBe(businessBody(business));
  });

  test("encodes what a person types: ampersands, plus signs, newlines and non-ASCII text", () => {
    const body = businessBody({ ...business, company: "Müller & Söhne + Co", use: "line one\nline two & three" });
    expect(new URL(mailto("Business License", body)).searchParams.get("body")).toBe(body);
    const url = mailto("Business License", body);
    expect(url).not.toMatch(/[ \n]/);
    expect(url.split("&")).toHaveLength(2); // only the one that separates subject from body
  });
});
