import { useEffect, useRef, useState } from 'react';
import { ImagePlus, X } from 'lucide-react';
import { cn } from '@/lib/cn';
import { uploadFiles } from '@/api/uploads';
import { Spinner } from './Spinner';

type FileDropzoneProps = {
  images: string[];
  onChange: (images: string[]) => void;
  max?: number;
  /** so the form around it can wait: a photo still on its way is not in the form yet */
  onBusy?: (busy: boolean) => void;
};

export function FileDropzone({ images, onChange, max = 6, onBusy }: FileDropzoneProps) {
  const inputRef = useRef<HTMLInputElement>(null);
  // what is in the form when the upload ends: a photo taken off meanwhile must not
  // come back, and nothing may land in the next product once this form is closed
  const latest = useRef<string[] | null>(images);
  latest.current = images;
  useEffect(
    () => () => {
      latest.current = null;
    },
    [],
  );
  const [uploading, setUploading] = useState(false);
  const [dragging, setDragging] = useState(false);

  const upload = async (files: FileList | null) => {
    if (!files?.length) return;
    setUploading(true);
    onBusy?.(true);
    const urls = await uploadFiles(Array.from(files).slice(0, max - images.length));
    if (urls.length && latest.current) onChange([...latest.current, ...urls]);
    setUploading(false);
    onBusy?.(false);
  };

  return (
    <div className="flex flex-wrap gap-3">
      {images.map((url, i) => (
        <div key={url} className="group relative size-24 overflow-hidden rounded-md hairline">
          <img src={url} alt={`Upload ${i + 1}`} className="size-full object-cover" />
          <button
            type="button"
            aria-label="Remove image"
            onClick={() => onChange(images.filter((u) => u !== url))}
            className="absolute right-1 top-1 rounded-full bg-black/60 p-1.5 text-white transition-opacity duration-micro [@media(hover:hover)]:opacity-0 [@media(hover:hover)]:group-hover:opacity-100"
          >
            <X className="size-3.5" />
          </button>
        </div>
      ))}
      {images.length < max && (
        <button
          type="button"
          disabled={uploading}
          onClick={() => inputRef.current?.click()}
          onDragOver={(e) => {
            e.preventDefault();
            setDragging(true);
          }}
          onDragLeave={() => setDragging(false)}
          onDrop={(e) => {
            e.preventDefault();
            setDragging(false);
            if (!uploading) upload(e.dataTransfer.files);
          }}
          className={cn(
            'flex size-24 flex-col items-center justify-center gap-1 rounded-md border border-dashed text-xs text-mid transition-colors duration-micro hover:border-jade-500 hover:text-jade-ink',
            dragging && 'border-jade-500 bg-jade-500/5 text-jade-ink',
          )}
        >
          {uploading ? <Spinner className="size-5" /> : <ImagePlus className="size-5" />}
          {uploading ? 'Uploading…' : 'Add image'}
        </button>
      )}
      <input
        ref={inputRef}
        type="file"
        accept="image/*"
        multiple
        hidden
        onChange={(e) => {
          upload(e.target.files);
          e.target.value = '';
        }}
      />
    </div>
  );
}
