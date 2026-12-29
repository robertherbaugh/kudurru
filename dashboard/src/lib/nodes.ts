// Node readiness as the UI shows it (GET /nodes). The serving node asks its
// peers over the internal listener. A peer that did not answer has no `ready`,
// so a missing value is "unknown", not "not ready".
import type { NodeInfo } from '../api/types';

export interface Readiness {
  variant: 'success' | 'error' | 'neutral';
  label: string;
}

export function readiness(n: Pick<NodeInfo, 'ready'>): Readiness {
  if (n.ready === undefined) return { variant: 'neutral', label: 'readiness unknown' };
  return n.ready ? { variant: 'success', label: 'ready' } : { variant: 'error', label: 'not ready' };
}
