-- 0007_devices: how many managed devices a license covers (the devices claim
-- of its keys; dev-docs/device-agent.md 10.1) and how many a business request
-- asks about. null means no device number: a personal key then covers 100
-- devices on the node, which is its rule, and any other key none. A personal
-- license never has a number, which the last check holds whatever writes the
-- row. Order Forms keep their terms as jsonb, so they need no column:
-- services/orderForms.ts fills in what older forms do not have.

alter table licenses
  add column devices integer null
    constraint licenses_devices_check check (devices between 1 and 100000),
  add constraint licenses_personal_devices_check check (plan <> 'personal' or devices is null);
alter table business_requests
  add column devices integer null
    constraint business_requests_devices_check check (devices between 0 and 100000);

comment on column licenses.devices is 'The devices claim of the current key; null when the key names no device number (always for a personal key, which covers 100 devices on the node).';
comment on column business_requests.devices is 'Managed devices the form asked about; null when the question was not answered.';

-- No new grant: 0002 and 0005 grant select, insert and update on the whole
-- tables, which covers these columns.
