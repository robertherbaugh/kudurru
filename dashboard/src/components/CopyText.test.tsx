// Copying over https and over plain http, where a browser has no
// navigator.clipboard (dev-docs/device-agent.md 2.1).
import { fireEvent, render, screen } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { copyKeys, CopyText } from './CopyText';

function setClipboard(value: unknown): void {
  Object.defineProperty(navigator, 'clipboard', { configurable: true, value });
}

afterEach(() => {
  setClipboard(undefined);
  window.getSelection()?.removeAllRanges();
});

const LINK = 'kudurru-agent://enroll#kdl1_sample';

describe('CopyText', () => {
  it('writes to the clipboard and says so', async () => {
    const writeText = vi.fn(() => Promise.resolve());
    setClipboard({ writeText });
    render(<CopyText text={LINK} label="Copy link" name="Link" />);
    fireEvent.click(screen.getByRole('button', { name: 'Copy link' }));
    expect(await screen.findByText('Copied.')).toBeInTheDocument();
    expect(writeText).toHaveBeenCalledWith(LINK);
  });

  it('selects the text and names the keys without a clipboard', () => {
    setClipboard(undefined);
    render(<CopyText text={LINK} label="Copy link" name="Link" />);
    fireEvent.click(screen.getByRole('button', { name: 'Copy link' }));
    expect(screen.getByText('Press Ctrl+C to copy the selected text.')).toBeInTheDocument();
    expect(window.getSelection()?.toString()).toBe(LINK);
  });

  it('does the same when the browser refuses the clipboard', async () => {
    setClipboard({ writeText: () => Promise.reject(new Error('denied')) });
    render(<CopyText text={LINK} label="Copy link" name="Link" />);
    fireEvent.click(screen.getByRole('button', { name: 'Copy link' }));
    expect(await screen.findByText('Press Ctrl+C to copy the selected text.')).toBeInTheDocument();
    expect(window.getSelection()?.toString()).toBe(LINK);
  });

  it('knows the keys of a Mac', () => {
    expect(copyKeys('MacIntel')).toBe('Command+C');
    expect(copyKeys('Win32')).toBe('Ctrl+C');
    expect(copyKeys('Linux x86_64')).toBe('Ctrl+C');
  });
});
