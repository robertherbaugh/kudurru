// The key of this node: paste it here (PUT /license, dev-docs/device-agent.md
// 8.1), or put it where the node reads it. A pasted key works at once.
import { Banner } from '@astryxdesign/core/Banner';
import { Button } from '@astryxdesign/core/Button';
import { Collapsible } from '@astryxdesign/core/Collapsible';
import { Link } from '@astryxdesign/core/Link';
import { HStack, VStack } from '@astryxdesign/core/Stack';
import { Text } from '@astryxdesign/core/Text';
import { useQueryClient } from '@tanstack/react-query';
import { useState, type FormEvent } from 'react';
import { qk, useApi, useCan, useCannotReason, useClusterInfo } from '../api/context';
import type { LicenseInfo } from '../api/types';
import { LICENSE_CONTACT, LICENSE_PAGE_URL, LICENSE_TEXT_URL, LICENSING_URL, licenseKeyError, planLabel } from '../lib/license';
import { errorText } from './Feedback';
import { TextAreaField } from './fields/TextField';
import { Panel } from './layout/Page';

const NOT_ON_KUBERNETES = 'On Kubernetes the key comes from a Secret. In Helm, set license.existingSecret.';

/** <form> attributes the Astryx stack props do not type (they reach the element). */
const formAttrs: object = { noValidate: true };

export function LicenseKeyPanel({ license, focus }: { license: LicenseInfo | undefined; focus: boolean }) {
  const api = useApi();
  const qc = useQueryClient();
  const can = useCan();
  const cannot = useCannotReason();
  const cluster = useClusterInfo().data;
  const [key, setKey] = useState('');
  const [error, setError] = useState<string>();
  const [saving, setSaving] = useState(false);
  const [saved, setSaved] = useState<LicenseInfo>();

  const reason = cluster?.driver === 'kube' ? NOT_ON_KUBERNETES : cannot('settings', 'write');
  const several = cluster?.driver !== 'kube' && ((license?.nodesInUse ?? 1) > 1 || cluster?.role === 'primary' || cluster?.role === 'follower');

  const save = async () => {
    setSaved(undefined);
    if (!key.trim()) {
      setError('Paste the license key first.');
      return;
    }
    setSaving(true);
    setError(undefined);
    try {
      const next = await api.license.put(key.trim());
      qc.setQueryData(qk.license, next);
      setKey('');
      setSaved(next);
      // Pages that a new key opens read their data again.
      void qc.invalidateQueries({ queryKey: qk.license });
      void qc.invalidateQueries({ queryKey: qk.devices() });
      void qc.invalidateQueries({ queryKey: qk.messages });
    } catch (err) {
      setError(licenseKeyError(err) ?? errorText(err));
    } finally {
      setSaving(false);
    }
  };

  return (
    <Panel title="License key" headingId="license-key-title">
      <VStack gap={3}>
        <VStack
          as="form"
          gap={3}
          {...formAttrs}
          onSubmit={(e: FormEvent) => {
            e.preventDefault();
            void save();
          }}
        >
          <TextAreaField
            label="License key"
            value={key}
            onChange={(v) => {
              setKey(v);
              setError(undefined);
            }}
            rows={3}
            mono
            hasAutoFocus={focus && !reason}
            hasSpellCheck={false}
            autoComplete="off"
            isDisabled={!!reason}
            disabledMessage={reason}
            error={error}
            help={
              reason ??
              (several
                ? 'Each node of this cluster keeps its own key. Save it here, then do the same in the dashboard of every other node.'
                : 'Paste the whole key. It works at once, without a restart.')
            }
          />
          <HStack>
            <Button type="submit" label="Save key" variant="primary" isLoading={saving} isDisabled={!!reason} tooltip={reason} />
          </HStack>
        </VStack>
        {saved ? (
          <Banner
            status="success"
            title="The license key is saved"
            description={`${saved.plan ? `${planLabel(saved.plan)}. ` : ''}The features it covers are ready to use.${several ? ' Save it on every other node too.' : ''}`}
            endContent={saved.features.includes('devices') && saved.devices > 0 && can('devices', 'enroll') ? <Link href="/devices?add=1">Add a device</Link> : undefined}
            collapsible={false}
          />
        ) : null}
        <Text as="p">
          A free personal/nonprofit key covers up to 3 nodes and 100 managed devices for eligible community use. Ask for it on{' '}
          <Link href={LICENSE_PAGE_URL}>kudurru.io/license</Link>, which also says what each key unlocks. Commercial features depend on the accepted agreement and Order Form: write to{' '}
          <Link href={`mailto:${LICENSE_CONTACT}`}>{LICENSE_CONTACT}</Link>. The rules are in the{' '}
          <Link href={LICENSING_URL}>licensing docs</Link> and the license is the <Link href={LICENSE_TEXT_URL}>Kudurru Community License</Link>.
        </Text>
        <Collapsible trigger={<Text>Other ways to add the key</Text>} defaultIsOpen={false} chevronPosition="start">
          <VStack gap={2} paddingBlock={2}>
            <Text as="p">Put the key where the node can read it, then wait up to a minute (no restart). The first match wins, and a key saved above is the last one:</Text>
            <VStack gap={1}>
              <Text type="code">kudurru serve --license-key &lt;key&gt;</Text>
              <Text type="code">KUDURRU_LICENSE_KEY=&lt;key&gt;</Text>
              <Text type="code">KUDURRU_LICENSE_KEY_FILE=/run/secrets/license_key</Text>
              <Text type="code">&lt;node.dataDir&gt;/license.key</Text>
            </VStack>
            <Text as="p">
              <Text type="code">kudurru license status</Text> shows what a node would run with and <Text type="code">kudurru license verify &lt;key&gt;</Text> checks a key without starting anything. In Helm, set{' '}
              <Text type="code">license.existingSecret</Text>.
            </Text>
          </VStack>
        </Collapsible>
      </VStack>
    </Panel>
  );
}
