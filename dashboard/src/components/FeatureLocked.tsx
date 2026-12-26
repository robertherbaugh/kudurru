// What a page shows instead of its content when its feature needs a license
// key (GET /license `features`): a short explanation and the way forward.
// The page makes no request for the locked data, so the server logs no 402.
import { EmptyState } from '@astryxdesign/core/EmptyState';
import { Link } from '@astryxdesign/core/Link';
import { Text } from '@astryxdesign/core/Text';
import { HStack } from '@astryxdesign/core/Stack';
import { Lock } from 'lucide-react';
import { useLicense } from '../api/hooks';
import { featureLabel, LICENSE_KEY_HREF, LICENSE_PAGE_URL, lockedSentence } from '../lib/license';

/** The two ways on for a server without a key: get one, and put it in. */
export function KeyLinks() {
  return (
    <HStack gap={4} wrap="wrap">
      <Link href={LICENSE_PAGE_URL} isExternalLink>
        Get a free key
      </Link>
      <Link href={LICENSE_KEY_HREF}>Enter a license key</Link>
    </HStack>
  );
}

export interface FeatureLockedProps {
  feature: string;
  what?: string;
  /** Another reason than a missing key, in place of the general title and sentence. */
  lock?: { title: string; description: string };
  /** Links to the field for the key on the License page, also when there is a key. */
  asksForKey?: boolean;
  /** Whether this server has no key at all, from a caller that knows it without settings.read. */
  hasNoKey?: boolean;
}

export function FeatureLocked({ feature, what, lock, asksForKey, hasNoKey }: FeatureLockedProps) {
  const license = useLicense();
  const name = what ?? featureLabel(feature);
  return (
    <EmptyState
      data-testid={`locked-${feature}`}
      icon={<Lock size={32} aria-hidden="true" />}
      title={lock?.title ?? `${name} needs a license key`}
      description={lock?.description ?? lockedSentence(name)}
      actions={
        (hasNoKey ?? license.data?.state === 'community') ? (
          <KeyLinks />
        ) : (
          <Text>
            <Link href={asksForKey ? LICENSE_KEY_HREF : '/license'}>{asksForKey ? 'Enter a license key' : 'View license'}</Link>
          </Text>
        )
      }
    />
  );
}
