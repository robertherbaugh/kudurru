// "Create account" for an invited person who has no account at the identity
// provider yet (AUTHENTIK_ENROLLMENT_FLOW; authentik only: OpenID Connect
// has no standard way to start a registration).
//
// GET /api/v1/auth/login?next=/invites/<token>&signup=1 starts the same
// sign-in as the button, but sends the browser to authentik's enrollment
// flow with the authorization request as the flow's `next`. The person
// registers, authentik signs them in and goes on to the callback, which
// lands on the invite page. The new account gets no access by itself: the
// invite is still accepted there.
//
// With AUTHENTIK_INVITATION_FLOW and AUTHENTIK_API_TOKEN the portal first
// creates an authentik invitation that holds the invited address and sends
// the person to that flow (deploy/authentik-invited.yaml), which opens only
// with an invitation. When authentik does not create one, the person gets
// the public flow of AUTHENTIK_ENROLLMENT_FLOW instead and types the address.
//
// Only a working invite starts a sign-up. Such a sign-in may take
// SIGNUP_TTL_MS (the public flow may confirm an address by mail), and
// without that rule anyone could fill the table of sign-ins in flight with
// long-lived rows.

import { authentikBaseUrl, type Config } from '../config';
import type { Queryable } from '../db/sql';
import type { Logger } from '../log';
import { openInvite } from '../services/members';
import { describeError } from './oidc';

/** How long a sign-in that starts with a registration may take, and how long its authentik invitation works. */
export const SIGNUP_TTL_MS = 60 * 60_000;

/** How long the portal waits for authentik's API in all before the person gets the public flow. */
export const AUTHENTIK_TIMEOUT_MS = 5_000;

/** The name of every invitation the portal creates (authentik wants a slug); it names nobody. */
export const INVITATION_NAME = 'kudurru-license-portal';

const INVITE_PATH = /^\/invites\/([A-Za-z0-9_-]+)$/;
const UUID = /^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$/i;

export type AuthentikFetch = (url: string, init: RequestInit) => Promise<Response>;

/** authentik as the sign-up uses it: one per configuration (signupClientFor). */
export class SignupClient {
  private flowPk: string | null = null;

  constructor(
    private readonly config: Pick<Config, 'oidc' | 'signup'>,
    private readonly fetcher: AuthentikFetch = fetch,
  ) {}

  /**
   * The address of the enrollment flow (the one for invitations when there is one), which goes on to `authorizeUrl` when the
   * person has registered. null when no sign-up is configured, or when the
   * authorization endpoint is on another origin than the flow: authentik
   * follows only a relative `next`.
   */
  async enrollmentUrl(log: Logger, authorizeUrl: URL, email: string, expiresAt: Date): Promise<URL | null> {
    const flow = this.config.signup.flow;
    const base = authentikBaseUrl(this.config.oidc.issuer);
    if (flow === null || base === null) return null;
    if (new URL(base).origin !== authorizeUrl.origin) {
      log.warn('sign-up not started: the authorization endpoint is not on the origin of OIDC_ISSUER', { origin: authorizeUrl.origin });
      return null;
    }
    const { invitationFlow } = this.config.signup;
    const invitation = invitationFlow === null ? null : await this.invitation(log, base, invitationFlow, email, expiresAt);
    const url = new URL(`${base}/if/flow/${invitation === null ? flow : invitationFlow}/`);
    if (invitation !== null) url.searchParams.set('itoken', invitation);
    url.searchParams.set('next', authorizeUrl.pathname + authorizeUrl.search);
    return url;
  }

  /** A new invitation to `flow` for `email`, or null (no token, or authentik did not create it; logged without the address). */
  private async invitation(log: Logger, base: string, flow: string, email: string, expiresAt: Date): Promise<string | null> {
    const token = this.config.signup.apiToken;
    if (token === null) return null;
    const signal = AbortSignal.timeout(AUTHENTIK_TIMEOUT_MS);
    const api = async (path: string, body?: unknown): Promise<string> => {
      const res = await this.fetcher(`${base}/api/v3${path}`, {
        method: body === undefined ? 'GET' : 'POST',
        headers: { Accept: 'application/json', Authorization: `Bearer ${token}`, ...(body === undefined ? {} : { 'Content-Type': 'application/json' }) },
        // The token goes to this address and nowhere else.
        redirect: 'error',
        signal,
        ...(body === undefined ? {} : { body: JSON.stringify(body) }),
      });
      if (!res.ok) {
        await res.body?.cancel();
        throw new Error(`${path} answered ${res.status}`);
      }
      const { pk } = (await res.json()) as { pk?: unknown };
      if (typeof pk !== 'string' || !UUID.test(pk)) throw new Error(`${path} answered without a pk`);
      return pk;
    };
    try {
      // Bound to the one flow: the invitation opens no other flow that asks for one.
      this.flowPk ??= await api(`/flows/instances/${flow}/`);
      return await api('/stages/invitation/invitations/', {
        name: INVITATION_NAME,
        flow: this.flowPk,
        expires: expiresAt.toISOString(),
        fixed_data: { email },
        // authentik deletes a single-use invitation when the form opens, so opening it again would fail.
        single_use: false,
      });
    } catch (e) {
      // The flow may have been recreated under the same slug: look it up again next time.
      this.flowPk = null;
      log.warn('authentik invitation not created; the public sign-up form opens instead', { err: describeError(e) });
      return null;
    }
  }
}

const clients = new WeakMap<Config, SignupClient>();

/** The SignupClient of a configuration (one per Config object, so per server). */
export function signupClientFor(config: Config): SignupClient {
  let c = clients.get(config);
  if (!c) {
    c = new SignupClient(config);
    clients.set(config, c);
  }
  return c;
}

/** Replaces the SignupClient of a configuration (tests: a fake authentik). */
export function setSignupClient(config: Config, client: SignupClient): void {
  clients.set(config, client);
}

/** The invited address when `next` is the page of an invite that still works, else null. */
export async function invitedEmail(q: Queryable, next: string, now: Date): Promise<string | null> {
  const token = INVITE_PATH.exec(next)?.[1];
  return token === undefined ? null : openInvite(q, token, now);
}
