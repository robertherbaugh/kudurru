// A text to copy: a link, a command, a code. Over https the button writes to
// the clipboard. A dashboard on plain http has no navigator.clipboard, so the
// button selects the text instead and says which keys copy it
// (dev-docs/device-agent.md 2.1).
import { Button } from '@astryxdesign/core/Button';
import { CodeBlock } from '@astryxdesign/core/CodeBlock';
import { HStack, VStack } from '@astryxdesign/core/Stack';
import { Text } from '@astryxdesign/core/Text';
import { useRef, useState } from 'react';

/** The keys that copy a selection on this computer. */
export function copyKeys(platform: string = navigator.platform): string {
  return /mac|iphone|ipad/i.test(platform) ? 'Command+C' : 'Ctrl+C';
}

export interface CopyTextProps {
  text: string;
  /** The button, such as "Copy link". */
  label: string;
  /** What the text is, for screen readers. */
  name: string;
  variant?: 'primary' | 'secondary';
  /** A long text on one line that scrolls (a link), or wrapped (a command). */
  isWrapped?: boolean;
  testId?: string;
}

export function CopyText({ text, label, name, variant = 'secondary', isWrapped = true, testId }: CopyTextProps) {
  const block = useRef<HTMLPreElement>(null);
  const [state, setState] = useState<'idle' | 'copied' | 'selected'>('idle');

  const select = () => {
    const node = block.current?.querySelector('code') ?? block.current;
    const selection = window.getSelection();
    if (node && selection) {
      const range = document.createRange();
      range.selectNodeContents(node);
      selection.removeAllRanges();
      selection.addRange(range);
    }
    setState('selected');
  };
  const copy = () => {
    // Undefined outside a secure context, whatever the type says.
    const clipboard = navigator.clipboard as Clipboard | undefined;
    if (!clipboard) {
      select();
      return;
    }
    clipboard.writeText(text).then(() => setState('copied'), select);
  };

  return (
    <VStack gap={2} data-testid={testId}>
      <CodeBlock ref={block} code={text} aria-label={name} hasCopyButton={false} hasLanguageLabel={false} isWrapped={isWrapped} maxHeight={160} width="100%" />
      <HStack gap={2} vAlign="center" wrap="wrap">
        <Button label={label} variant={variant} onClick={copy} />
        <Text type="supporting" role="status">
          {state === 'copied' ? 'Copied.' : state === 'selected' ? `Press ${copyKeys()} to copy the selected text.` : ''}
        </Text>
      </HStack>
    </VStack>
  );
}
