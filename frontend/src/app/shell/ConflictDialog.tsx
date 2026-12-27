import { isConflict } from '@/api/http';
import { Button } from '@/ui/Button';
import { Modal } from '@/ui/Modal';

/** Two people edited the same thing: the second one decides, instead of silently undoing the first. */
export function ConflictDialog({
  error,
  onLoadLatest,
  onOverwrite,
  onClose,
}: {
  /** the refused save; anything but a conflict keeps the dialog shut */
  error: unknown;
  onLoadLatest: () => void;
  onOverwrite: () => void;
  onClose: () => void;
}) {
  const open = isConflict(error);
  return (
    <Modal open={open} onClose={onClose} title="Changed while you were editing">
      <p className="text-sm leading-relaxed text-mid first-letter:uppercase">
        {open && error.message}. Load the latest to see their change, or save yours over it.
      </p>
      <div className="mt-5 flex flex-wrap gap-3">
        <Button onClick={onLoadLatest}>Load the latest</Button>
        <Button variant="secondary" onClick={onOverwrite}>
          Save mine over it
        </Button>
      </div>
    </Modal>
  );
}
