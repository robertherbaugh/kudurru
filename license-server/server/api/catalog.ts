// GET /api/v1/catalog (design spec §8): the plans, features and policy the
// UI words and validates with, whether keys can be signed (and with a test
// key), whether mail is configured, today as the server sees it (UTC) and
// whether personal keys wait for an admin's approval.

import type { ResponseOf } from '../../shared/api';
import { json } from '../http/errors';
import type { PartialHandlerMap } from '../http/types';
import { catalog } from '../services/system';

export const catalogHandlers: PartialHandlerMap = {
  catalog: async (ctx) => json<ResponseOf<'catalog'>>(await catalog(ctx.db, ctx.signing, ctx.mailer, ctx.now)),
};
