// A client as the lists name it: a link to its page, with the address or
// client ID behind a display name. A managed device is one client under its
// own name, whatever address it asks from (dev-docs/device-agent.md 9.2), so
// its row says that it is a device and leads to the device as well.
import { Code } from '@astryxdesign/core/Code';
import { Icon } from '@astryxdesign/core/Icon';
import { Link } from '@astryxdesign/core/Link';
import { Text } from '@astryxdesign/core/Text';
import { Laptop } from 'lucide-react';
import type { ReactNode } from 'react';
import type { DeviceInfo } from '../api/types';
import { clientLabel, deviceHref, isDeviceName } from '../lib/devices';
import { clientHref } from '../lib/policies';

export interface ClientNameProps {
  client: { key: string; name?: string };
  /** The device behind a device row, when the viewer may see it (useDeviceIDs). */
  device?: DeviceInfo;
  /** More after the name. */
  children?: ReactNode;
}

export function ClientName({ client, device, children }: ClientNameProps) {
  const isDevice = isDeviceName(client.key);
  return (
    <Text>
      {isDevice ? <DeviceMark /> : null}
      <Link href={clientHref(client.key)} type="inherit" color="inherit" hasUnderline>
        {isDevice ? clientLabel(client.key) : (client.name ?? client.key)}
      </Link>
      {isDevice ? (
        <Text type="supporting">
          {' '}
          {device ? (
            <Link href={deviceHref(device)} type="inherit" color="inherit" hasUnderline>
              managed device
            </Link>
          ) : (
            'managed device'
          )}
        </Text>
      ) : client.name ? (
        <Text type="supporting">
          {' '}
          <Code color="inherit" size="inherit">
            {client.key}
          </Code>
        </Text>
      ) : null}
      {children}
    </Text>
  );
}

/** The sign in front of a device's name, on the line of the text. */
export function DeviceMark() {
  return <Icon icon={Laptop} size="sm" color="secondary" label="Managed device" style={{ display: 'inline', verticalAlign: 'text-bottom', marginInlineEnd: 'var(--spacing-1)' }} />;
}
