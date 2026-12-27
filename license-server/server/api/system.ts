// GET /api/v1/system (design spec §7 /system): the System page. No secrets:
// services/system.ts builds it from the configuration, the signing state and
// the portal's settings, without the seed, the client secret or any URL with
// credentials. PATCH /api/v1/settings changes those settings (settings.write,
// superadmin; services/settings.ts), the only thing the page changes.

import type { ResponseOf, UpdateSettingsBody } from '../../shared/api';
import { MAX_AUTO_APPROVE_PER_DAY } from '../../shared/catalog';
import { readJson, v, validate } from '../http/body';
import { HttpError, json } from '../http/errors';
import type { PartialHandlerMap } from '../http/types';
import { updateSettings } from '../services/settings';
import { systemInfo } from '../services/system';
import { actorFromCtx, inTransaction } from '../services/types';

const SETTINGS = {
  personalAutoApprove: v.optional(v.bool()),
  personalAutoApproveMaxPerDay: v.optional(v.int({ min: 0, max: MAX_AUTO_APPROVE_PER_DAY })),
};
const SettingsShape = v.object(SETTINGS);

/** The PATCH body: at least one setting, and no unknown one (ignored, a misspelled setting would look saved). */
function parseSettings(raw: unknown): UpdateSettingsBody {
  const body = validate(SettingsShape, raw);
  const unknown = Object.keys(raw as object).filter((k) => !Object.hasOwn(SETTINGS, k));
  if (unknown.length > 0) throw new HttpError(400, 'invalid', `The portal has no such setting: ${unknown.join(', ')}.`, { fields: unknown });
  if (Object.keys(body).length === 0) throw new HttpError(400, 'invalid', 'Give at least one setting to change.', { fields: Object.keys(SETTINGS) });
  return body;
}

export const systemHandlers: PartialHandlerMap = {
  system: async (ctx) => json<ResponseOf<'system'>>(await systemInfo(ctx.db, ctx.config, ctx.signing, ctx.mailer, ctx.now)),

  settingsUpdate: async (ctx) => {
    const body = await readJson(ctx, parseSettings);
    return json<ResponseOf<'settingsUpdate'>>(await inTransaction(ctx, actorFromCtx(ctx), (s) => updateSettings(s, body)));
  },
};
