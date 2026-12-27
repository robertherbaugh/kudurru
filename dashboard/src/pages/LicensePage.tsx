// License (/license): what this node runs with (GET /license) and what the
// key unlocks. kudurru is source-available; eligible community use is free and a key
// is only needed for more than one node and the licensed features. A key is
// pasted here or put in place with the environment, a file or the command line
// (docs/architecture/licensing.md). Without a valid key the field comes first.
import { Badge } from '@astryxdesign/core/Badge';
import { Grid } from '@astryxdesign/core/Grid';
import { MetadataList, MetadataListItem } from '@astryxdesign/core/MetadataList';
import { HStack } from '@astryxdesign/core/Stack';
import { pixel, proportional, Table, type TableColumn } from '@astryxdesign/core/Table';
import { Text } from '@astryxdesign/core/Text';
import { Check, Lock } from 'lucide-react';
import { useState } from 'react';
import { useSession } from '../api/context';
import { useLicense } from '../api/hooks';
import { ErrorBanner, Loading } from '../components/Feedback';
import { LicenseKeyPanel } from '../components/LicenseKeyPanel';
import { Page, PageHeader, Panel } from '../components/layout/Page';
import { formatExact } from '../lib/format';
import { deviceLimitLabel, FEATURES, planLabel, policyLimitLabel, stateLabel, stateTone, type FeatureInfo } from '../lib/license';
import { useSearchParams } from '../lib/router';

type Row = FeatureInfo & { included: boolean } & Record<string, unknown>;

function day(iso: string | undefined): string {
  if (!iso) return '–';
  const t = Date.parse(iso);
  return Number.isNaN(t) ? iso : new Date(t).toLocaleDateString(undefined, { year: 'numeric', month: 'long', day: 'numeric' });
}

export default function LicensePage() {
  const q = useLicense();
  const l = q.data;
  const [params] = useSearchParams();
  // Once per visit, so that the panel does not move when a pasted key becomes valid.
  const [lacksKey, setLacksKey] = useState<boolean>();
  if (l && lacksKey === undefined) setLacksKey(l.state !== 'active' && l.state !== 'grace');
  const { data: me } = useSession();
  // Only when it is known who asks: the field takes the focus as it appears.
  const keyPanel = me && <LicenseKeyPanel key="license-key" license={l} focus={params.get('key') !== null} />;

  const columns: TableColumn<Row>[] = [
    {
      key: 'label',
      header: 'Feature',
      width: proportional(2, { minWidth: 180 }),
      renderCell: (f) => <Text weight="semibold">{f.label}</Text>,
    },
    { key: 'unlocks', header: 'What the key unlocks', width: proportional(5, { minWidth: 260 }), renderCell: (f) => <Text color="secondary">{f.unlocks}</Text> },
    {
      key: 'included',
      header: 'On this node',
      width: pixel(150),
      renderCell: (f) =>
        f.included ? (
          <HStack gap={1} vAlign="center" data-testid={`feature-${f.key}`}>
            <Check size={14} aria-hidden="true" />
            <Text weight="semibold">Included</Text>
          </HStack>
        ) : (
          <HStack gap={1} vAlign="center" data-testid={`feature-${f.key}`}>
            <Lock size={14} aria-hidden="true" />
            <Text color="secondary">Needs a key</Text>
          </HStack>
        ),
    },
  ];

  return (
    <Page>
      <PageHeader
        title="License"
        meta={l ? <Badge variant={stateTone(l.state)} label={stateLabel(l.state)} /> : null}
        description="kudurru is source-available: eligible personal and nonprofit use is free; business and government production requires an agreement. A key unlocks more nodes, more policies and the features below. DNS answering never depends on a key."
      />
      {q.error ? <ErrorBanner error={q.error} /> : null}
      {q.isLoading ? <Loading /> : null}
      {lacksKey ? keyPanel : null}
      {l ? (
        <>
          <Grid columns={{ minWidth: 420, repeat: 'fit' }} gap={4}>
            <Panel title="This node" headingId="license-node-title">
              <MetadataList columns="multi">
                <MetadataListItem label="State">{stateLabel(l.state)}</MetadataListItem>
                {l.plan ? <MetadataListItem label="Plan">{planLabel(l.plan)}</MetadataListItem> : null}
                {l.licensee ? <MetadataListItem label="Licensee">{l.licensee}</MetadataListItem> : null}
                {l.id ? (
                  <MetadataListItem label="License ID">
                    <Text type="code" size="sm">
                      {l.id}
                    </Text>
                  </MetadataListItem>
                ) : null}
                {l.source ? <MetadataListItem label="Read from">{l.source}</MetadataListItem> : null}
                {l.expiresAt ? <MetadataListItem label="Expires">{day(l.expiresAt)}</MetadataListItem> : null}
                {l.state === 'grace' && l.graceEndsAt ? <MetadataListItem label="Grace period ends">{day(l.graceEndsAt)}</MetadataListItem> : null}
              </MetadataList>
              {l.error ? (
                <Text color="primary" as="p">
                  {l.error}
                </Text>
              ) : null}
            </Panel>
            <Panel title="Limits" headingId="license-limits-title">
              <MetadataList columns="multi">
                <MetadataListItem label="Nodes">
                  <Text type="inherit" data-testid="license-nodes">
                    {formatExact(l.nodesInUse)} of {formatExact(l.nodes)}
                    {l.overLimit ? ' (over the limit: configuration changes are refused)' : ''}
                  </Text>
                </MetadataListItem>
                <MetadataListItem label="Managed devices">
                  <Text type="inherit" data-testid="license-devices">
                    {deviceLimitLabel(l)}
                    {l.devicesOverLimit && l.devices > 0 ? ' (over the limit: no new devices)' : ''}
                  </Text>
                </MetadataListItem>
                <MetadataListItem label="Policies">{policyLimitLabel(l.policyLimit)}</MetadataListItem>
              </MetadataList>
              <Text type="supporting" as="p">
                Limits only narrow configuration changes. Queries are answered the same with any key, with none, and with an expired one. Enrolled devices keep working.
              </Text>
            </Panel>
          </Grid>
          <Panel title="Features" headingId="license-features-title">
            <Table<Row>
              aria-label="Licensed features"
              density="compact"
              idKey="key"
              data={FEATURES.map((f) => ({ ...f, included: l.features.includes(f.key) }))}
              columns={columns}
            />
          </Panel>
        </>
      ) : null}
      {(l || q.error) && !lacksKey ? keyPanel : null}
    </Page>
  );
}
