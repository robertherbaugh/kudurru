// The portal's own settings (portal_settings, one row: migration 0008):
// whether personal keys are approved automatically, and up to how many new
// ones a day. A superadmin changes them on the System page (settings.write);
// everything else the portal runs with is the operator's configuration
// (config.ts). Read from the database for every use and never cached: several
// containers may run, and a change counts from the next request on.

import type { PortalSettings, UpdateSettingsBody } from '../../shared/api';
import { isoOrNull, one, type Queryable } from '../db/sql';
import { auditCtx } from './audit';
import { actorRef } from './customers';
import { actorColumns, type ServiceCtx } from './types';

interface SettingsRow {
  personal_auto_approve: boolean;
  personal_auto_approve_max_per_day: number;
  updated_at: Date | null;
  updated_by: string | null;
  updated_by_label: string;
}

function settingsDto(r: SettingsRow): PortalSettings {
  return {
    personalAutoApprove: r.personal_auto_approve,
    personalAutoApproveMaxPerDay: r.personal_auto_approve_max_per_day,
    updatedAt: isoOrNull(r.updated_at),
    updatedBy: r.updated_at ? actorRef(r.updated_by, r.updated_by_label) : null,
  };
}

/** The settings as they are now. */
export async function readSettings(q: Queryable): Promise<PortalSettings> {
  return settingsDto(one(await q<SettingsRow[]>`select * from portal_settings`, 'portal_settings row'));
}

/**
 * PATCH /settings: changes the given settings, audited settings.updated with
 * what changed, from and to (the row is locked, so `from` is what the change
 * replaced). Nothing is written when nothing changes. Requests that already
 * wait are not decided by it.
 */
export async function updateSettings(ctx: ServiceCtx, body: UpdateSettingsBody): Promise<PortalSettings> {
  const before = settingsDto(one(await ctx.tx<SettingsRow[]>`select * from portal_settings for update`, 'portal_settings row'));
  const next = {
    personalAutoApprove: body.personalAutoApprove ?? before.personalAutoApprove,
    personalAutoApproveMaxPerDay: body.personalAutoApproveMaxPerDay ?? before.personalAutoApproveMaxPerDay,
  };
  const changes: Record<string, { from: boolean | number; to: boolean | number }> = {};
  for (const key of ['personalAutoApprove', 'personalAutoApproveMaxPerDay'] as const) {
    if (next[key] !== before[key]) changes[key] = { from: before[key], to: next[key] };
  }
  if (Object.keys(changes).length === 0) return before;
  const by = actorColumns(ctx.actor);
  const rows = await ctx.tx<SettingsRow[]>`
    update portal_settings set personal_auto_approve = ${next.personalAutoApprove}, personal_auto_approve_max_per_day = ${next.personalAutoApproveMaxPerDay},
           updated_at = ${ctx.now}, updated_by = ${by.id}, updated_by_label = ${by.label}
    returning *`;
  await auditCtx(ctx, { action: 'settings.updated', targetType: 'settings', targetId: 'portal', details: changes });
  return settingsDto(one(rows, 'portal_settings row'));
}
