// The managed devices of a key, in the issue wizard and in a license's
// Terms (dev-docs/device-agent.md 10.1): a number for a paid or trial key,
// empty for none. A personal key always covers PERSONAL_DEVICES and carries
// no number, so it gets a sentence and no field.
import { MetadataList, MetadataListItem } from '@astryxdesign/core/MetadataList';
import { devicesInWords, MAX_DEVICES, type Plan } from '@shared/catalog';
import { NumberField } from '../ui/fields/NumberField';

/** The label of the number everywhere a key's terms are shown. */
export const DEVICES_LABEL = 'Managed devices';

export interface DevicesFieldProps {
  plan: Plan;
  /** As typed; '' for no number. */
  value: string;
  onChange: (v: string) => void;
  /** The number just put Managed devices into the feature list: say so. */
  addedFeature?: boolean | undefined;
  error?: string | undefined;
}

export function DevicesField({ plan, value, onChange, addedFeature, error }: DevicesFieldProps) {
  if (plan === 'personal') {
    return (
      <MetadataList>
        <MetadataListItem label={DEVICES_LABEL}>{devicesInWords({ plan, devices: null, features: null })}. A personal key carries no device number.</MetadataListItem>
      </MetadataList>
    );
  }
  return (
    <NumberField
      label={DEVICES_LABEL}
      value={value}
      onChange={onChange}
      min={1}
      max={MAX_DEVICES}
      optional
      help={addedFeature ? 'Managed devices was added to the features below.' : 'Laptops and desktops enrolled at one time. Empty: this key enrolls no devices.'}
      error={error}
    />
  );
}
