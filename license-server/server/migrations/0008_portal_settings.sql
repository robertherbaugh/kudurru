-- 0008_portal_settings: the settings a superadmin changes on the System page
-- (README, "Approving personal keys"; services/settings.ts): whether personal
-- keys are approved automatically, and up to how many new ones a day. They
-- take effect with the next request, in every container.
--
-- And a new review reason, rejected_before: a request from an address whose
-- earlier request was rejected waits for an admin, until a personal key is
-- signed for the person (services/personal.ts rejectedBefore).

-- Exactly one row: the key has one possible value, this migration inserts
-- it, and the runtime role may not insert or delete.
create table portal_settings (
  id boolean primary key default true check (id),
  personal_auto_approve boolean not null default true,
  personal_auto_approve_max_per_day integer not null default 50 check (personal_auto_approve_max_per_day between 0 and 1000000),
  -- Null until somebody changes a setting.
  updated_at timestamptz null,
  updated_by text null references users (id) on delete set null,
  updated_by_label text not null default ''
);
create index portal_settings_updated_by_idx on portal_settings (updated_by);
comment on table portal_settings is 'The settings of the portal, one row: automatic approval of personal keys and its number of new keys a day, and who changed them last. Every change is in audit_events (settings.updated).';
insert into portal_settings default values;

alter table license_requests
  drop constraint license_requests_review_reason_check,
  add constraint license_requests_review_reason_check
    check (review_reason in ('auto_approve_off', 'daily_cap', 'withdrawn_history', 'blocked', 'rejected_before'));
comment on table license_requests is 'Personal key requests that wait for an admin (a blocked email; a withdrawn license in the history; an earlier request that was rejected; the daily cap of automatic keys; automatic approval switched off). At most one open request per email.';

-- The runtime role's grants, as 0002 does: only when the role exists.
do $$
begin
  if exists (select 1 from pg_roles where rolname = 'license_portal_app') then
    grant select, update on portal_settings to license_portal_app;
  end if;
end
$$;
