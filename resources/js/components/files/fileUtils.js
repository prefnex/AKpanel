import {
  File, FileArchive, FileCode, FileImage, FileText, FileVideo, FileAudio, FileSpreadsheet, Folder, FileLock,
} from 'lucide-react';

export function humanSize(bytes) {
  if (bytes == null || Number.isNaN(bytes)) return '—';
  const u = ['B', 'KB', 'MB', 'GB', 'TB'];
  let i = 0;
  let n = Number(bytes);
  while (n >= 1024 && i < u.length - 1) {
    n /= 1024;
    i += 1;
  }
  return `${n >= 10 || i === 0 ? n.toFixed(0) : n.toFixed(1)} ${u[i]}`;
}

export function humanDuration(sec) {
  if (!Number.isFinite(sec) || sec < 0) return '';
  if (sec < 60) return `${Math.max(1, Math.round(sec))}s`;
  const m = Math.floor(sec / 60);
  if (m < 60) return `${m}m ${Math.round(sec % 60)}s`;
  return `${Math.floor(m / 60)}h ${m % 60}m`;
}

export function relativeTime(iso) {
  if (!iso) return '';
  const t = new Date(iso).getTime();
  if (!t) return '';
  const d = (Date.now() - t) / 1000;
  if (d < 60) return 'just now';
  if (d < 3600) return `${Math.floor(d / 60)} min ago`;
  if (d < 86400) return `${Math.floor(d / 3600)} h ago`;
  if (d < 86400 * 7) return `${Math.floor(d / 86400)} d ago`;
  return new Date(iso).toLocaleDateString();
}

const CODE = new Set(['php', 'js', 'jsx', 'ts', 'tsx', 'css', 'scss', 'html', 'htm', 'json', 'xml', 'yml', 'yaml', 'py', 'go', 'sh', 'bash', 'rb', 'java', 'c', 'h', 'cpp', 'sql', 'vue', 'twig', 'blade', 'ini', 'conf', 'env', 'htaccess', 'toml', 'md']);
const ARCHIVE = new Set(['zip', 'tar', 'gz', 'tgz', 'bz2', 'xz', 'rar', '7z', 'zst']);
const IMAGE = new Set(['png', 'jpg', 'jpeg', 'gif', 'webp', 'svg', 'ico', 'bmp', 'avif']);
const VIDEO = new Set(['mp4', 'webm', 'mov', 'mkv', 'avi']);
const AUDIO = new Set(['mp3', 'wav', 'ogg', 'flac', 'm4a']);
const SHEET = new Set(['csv', 'xls', 'xlsx', 'ods']);
const TEXT = new Set(['txt', 'log', 'rtf', 'pdf', 'doc', 'docx']);

export function extOf(name) {
  const n = String(name || '').toLowerCase();
  if (n.startsWith('.') && !n.slice(1).includes('.')) return n.slice(1); // .htaccess, .env
  const i = n.lastIndexOf('.');
  return i > 0 ? n.slice(i + 1) : '';
}

export function fileKind(item) {
  if (item.is_dir) return 'folder';
  const e = extOf(item.name);
  if (item.is_image || IMAGE.has(e)) return 'image';
  if (item.is_archive || ARCHIVE.has(e)) return 'archive';
  if (CODE.has(e) || item.is_code) return 'code';
  if (VIDEO.has(e)) return 'video';
  if (AUDIO.has(e)) return 'audio';
  if (SHEET.has(e)) return 'sheet';
  if (TEXT.has(e)) return 'text';
  if (['key', 'pem', 'crt'].includes(e)) return 'key';
  return 'file';
}

export const KIND_ICON = {
  folder: { icon: Folder, cls: 'text-amber-500 fill-amber-500/20' },
  image: { icon: FileImage, cls: 'text-violet-500' },
  archive: { icon: FileArchive, cls: 'text-orange-500' },
  code: { icon: FileCode, cls: 'text-sky-500' },
  video: { icon: FileVideo, cls: 'text-pink-500' },
  audio: { icon: FileAudio, cls: 'text-emerald-500' },
  sheet: { icon: FileSpreadsheet, cls: 'text-green-600' },
  text: { icon: FileText, cls: 'text-muted-foreground' },
  key: { icon: FileLock, cls: 'text-yellow-600' },
  file: { icon: File, cls: 'text-muted-foreground' },
};

/** isEditable: text-like files the editor can open (binary formats are downloaded instead). */
export function isEditable(item) {
  if (item.is_dir) return false;
  const k = fileKind(item);
  if (k === 'code' || k === 'text' || k === 'sheet' || k === 'key') return !['pdf', 'doc', 'docx', 'xls', 'xlsx', 'ods'].includes(extOf(item.name));
  if (k === 'file') return item.size < 2 * 1024 * 1024;
  return extOf(item.name) === 'svg';
}

export function monacoLanguage(name) {
  const map = {
    php: 'php', js: 'javascript', jsx: 'javascript', ts: 'typescript', tsx: 'typescript', html: 'html', htm: 'html',
    css: 'css', scss: 'scss', json: 'json', yaml: 'yaml', yml: 'yaml', sql: 'sql', py: 'python', go: 'go',
    sh: 'shell', bash: 'shell', md: 'markdown', xml: 'xml', svg: 'xml', ini: 'ini', conf: 'ini', env: 'ini', htaccess: 'apache',
    rb: 'ruby', java: 'java', c: 'c', h: 'c', cpp: 'cpp', vue: 'html', twig: 'twig', toml: 'ini',
  };
  return map[extOf(name)] || 'plaintext';
}

export function joinPath(dir, name) {
  return `${String(dir).replace(/\/+$/, '')}/${String(name).replace(/^\/+/, '')}`;
}

export function parentOf(path) {
  const p = String(path).replace(/\/+$/, '');
  const i = p.lastIndexOf('/');
  return i <= 0 ? '/' : p.slice(0, i);
}

/** Octal mode → rwx triplets and back. */
export function octalToBits(oct) {
  const s = String(oct || '0644').replace(/^0+(?=\d{3})/, '').padStart(3, '0').slice(-3);
  return s.split('').map((d) => {
    const n = parseInt(d, 8) || 0;
    return { r: !!(n & 4), w: !!(n & 2), x: !!(n & 1) };
  });
}

export function bitsToOctal(bits) {
  return `0${bits.map((b) => (b.r ? 4 : 0) + (b.w ? 2 : 0) + (b.x ? 1 : 0)).join('')}`;
}
