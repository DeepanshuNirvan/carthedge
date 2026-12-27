import { toast } from '@/store/ui';
import { request } from './http';

const MAX_PIXELS = 2_000_000; // sharp on any screen we show it on, about 400 kB
const MAX_BYTES = 5 << 20; // the server hangs up on anything larger

/**
 * A camera photo is 3 to 15 MB and records where it was taken. What leaves the
 * phone is a light JPEG that does not. GIFs keep their frames and small PNGs
 * (logos) their transparency; what the browser cannot read goes as it is, and
 * the server says what it takes.
 */
export async function lightPhoto(file: File): Promise<File> {
  let out = file;
  if (file.type !== 'image/gif' && !(file.type === 'image/png' && file.size < 1 << 20)) {
    const src = URL.createObjectURL(file);
    try {
      const img = new Image();
      img.src = src;
      await img.decode();
      const scale = Math.min(1, Math.sqrt(MAX_PIXELS / (img.naturalWidth * img.naturalHeight)));
      const canvas = document.createElement('canvas');
      canvas.width = Math.round(img.naturalWidth * scale);
      canvas.height = Math.round(img.naturalHeight * scale);
      const ctx = canvas.getContext('2d')!;
      ctx.imageSmoothingQuality = 'high';
      ctx.fillStyle = 'white'; // JPEG would turn see-through parts black
      ctx.fillRect(0, 0, canvas.width, canvas.height);
      ctx.drawImage(img, 0, 0, canvas.width, canvas.height);
      const blob = await new Promise<Blob | null>((done) => canvas.toBlob(done, 'image/jpeg', 0.85));
      if (blob) out = new File([blob], 'photo.jpg', { type: 'image/jpeg' });
    } catch {
      // not a picture this browser knows
    } finally {
      URL.revokeObjectURL(src);
    }
  }
  if (out.size > MAX_BYTES) throw new Error('Photos can be up to 5 MB. Pick a smaller one.');
  return out;
}

let shrinking: Promise<unknown> = Promise.resolve();

/** One photo is made light at a time, whoever asks: a cheap phone never opens six camera photos at once. */
function lightInTurn(file: File) {
  const light = shrinking.then(() => lightPhoto(file));
  shrinking = light.catch(() => {});
  return light;
}

/** `source` says where the photo came from: the same source always gets the same address, so nothing is stored twice. */
export async function uploadFile(file: File, source = '') {
  const formData = new FormData();
  if (source) formData.append('source', source);
  formData.append('file', await lightInTurn(file));
  const { url } = await request<{ url: string }>('/api/v1/uploads', { method: 'POST', formData });
  return url;
}

/** One after another. A bad one does not drop the rest. */
export async function uploadFiles(files: File[]) {
  const urls: string[] = [];
  let problem = '';
  for (const file of files) {
    try {
      urls.push(await uploadFile(file));
    } catch (e) {
      problem = e instanceof Error ? e.message : 'Try again.';
    }
  }
  if (problem) toast('error', urls.length ? 'Some photos were not added' : 'Upload failed', problem);
  return urls;
}
