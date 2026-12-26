// A QR code of a short text, drawn as one SVG path (lib/qr.ts).
import { Card } from '@astryxdesign/core/Card';
import { useMemo } from 'react';
import { qrCode, qrPath } from '../lib/qr';

/** The light border that a camera needs, in modules. */
const MARGIN = 4;

export function QRCode({ text, label, size = 260 }: { text: string; label: string; size?: number }) {
  const modules = useMemo(() => qrCode(text), [text]);
  if (!modules) return null;
  const side = modules.length + 2 * MARGIN;
  // Black on white in both color schemes: many cameras do not read an inverted code.
  return (
    <Card padding={0} width={size}>
      <svg role="img" aria-label={label} viewBox={`0 0 ${side} ${side}`} width="100%" shapeRendering="crispEdges">
        <rect width={side} height={side} fill="white" />
        <path d={qrPath(modules, MARGIN)} fill="black" />
      </svg>
    </Card>
  );
}
