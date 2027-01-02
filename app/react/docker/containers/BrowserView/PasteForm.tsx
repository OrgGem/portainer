import { ClipboardPaste } from 'lucide-react';
import { useState } from 'react';

import { Button } from '@@/buttons';

// Long enough for a token or a certificate.
const maxLength = 10000;

// Text typed or pasted here is not kept: the form is removed once it is sent.
export function PasteForm({
  onSubmit,
  onCancel,
}: {
  onSubmit(text: string): void;
  onCancel(): void;
}) {
  const [text, setText] = useState('');

  return (
    <form
      className="space-y-2 px-3 pb-3"
      onSubmit={(event) => {
        event.preventDefault();
        onSubmit(text);
      }}
    >
      <label htmlFor="browser-paste-text" className="text-sm font-normal">
        Click the field in the remote browser first. Then put the text here and
        send it.
      </label>
      <textarea
        id="browser-paste-text"
        data-cy="browser-paste-text"
        className="form-control font-mono"
        rows={3}
        maxLength={maxLength}
        value={text}
        onChange={(event) => setText(event.target.value)}
        // Keep pasted secrets out of spelling services and form history.
        spellCheck={false}
        autoComplete="off"
        // The form opens on request, to be filled straight away.
        // eslint-disable-next-line jsx-a11y/no-autofocus
        autoFocus
      />
      <div className="flex gap-2">
        <Button
          type="submit"
          // The primary colour disappears into the dark display frame.
          color="default"
          icon={ClipboardPaste}
          disabled={!text}
          data-cy="browser-paste-send"
        >
          Paste into browser
        </Button>
        <Button
          color="default"
          onClick={onCancel}
          data-cy="browser-paste-close"
        >
          Cancel
        </Button>
      </div>
    </form>
  );
}
