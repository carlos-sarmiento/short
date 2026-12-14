// Client for short's browser API (served on the same origin, behind the gateway).

export type Kind = 'link' | 'paste' | 'file';
export type Visibility = 'public' | 'protected';

export type Item = {
  slug: string;
  kind: Kind;
  visibility: Visibility;
  target?: string;
  title?: string;
  filename?: string;
  content_type?: string;
  size: number;
  sha256?: string;
  hits: number;
  created_by: string;
  created_at: string;
  updated_at: string;
  expires_at?: string;
  url: string;
  expired: boolean;
};

export type Session = {
  subject: string;
  name: string;
  email: string;
  read_only: boolean;
  csrf: string;
  origin: string;
  max_upload_bytes: number;
  slug_pattern: string;
};

export class ApiError extends Error {
  readonly status: number;
  readonly code: string;
  constructor(status: number, code: string, message: string) {
    super(message);
    this.name = 'ApiError';
    this.status = status;
    this.code = code;
  }
}

let csrf = '';

async function call<T>(method: string, path: string, body?: BodyInit, json = true): Promise<T> {
  const headers: Record<string, string> = { Accept: 'application/json' };
  if (method !== 'GET') headers['X-Short-CSRF'] = csrf;
  if (body !== undefined && json) headers['Content-Type'] = 'application/json';
  const res = await fetch(path, { method, headers, body, credentials: 'same-origin' });
  if (res.status === 204) return undefined as T;
  const text = await res.text();
  let data: unknown = null;
  try {
    data = text ? JSON.parse(text) : null;
  } catch {
    data = null;
  }
  if (!res.ok) {
    const err = (data as { error?: { code?: string; message?: string } } | null)?.error;
    throw new ApiError(res.status, err?.code ?? 'http_' + res.status, err?.message ?? `The server answered ${res.status}.`);
  }
  return data as T;
}

export function errorMessage(e: unknown): string {
  return e instanceof Error ? e.message : String(e);
}

export type NewItem = {
  kind: Kind;
  visibility: Visibility;
  slug?: string;
  title?: string;
  target?: string;
  content?: string;
  expires_at?: string;
};

export const api = {
  async session(): Promise<Session> {
    const s = await call<Session>('GET', '/api/session');
    csrf = s.csrf;
    return s;
  },
  list(params: { q?: string; kind?: string; visibility?: string; limit?: number; offset?: number }) {
    const u = new URLSearchParams();
    for (const [k, v] of Object.entries(params)) if (v !== undefined && v !== '') u.set(k, String(v));
    return call<{ items: Item[]; total: number }>('GET', '/api/items?' + u.toString());
  },
  create(item: NewItem) {
    return call<Item>('POST', '/api/items', JSON.stringify(item));
  },
  upload(file: File, fields: { visibility: Visibility; slug?: string; title?: string; expires_at?: string }) {
    const fd = new FormData();
    for (const [k, v] of Object.entries(fields)) if (v) fd.append(k, v);
    fd.append('file', file, file.name);
    return call<Item>('POST', '/api/items', fd, false);
  },
  update(slug: string, patch: { visibility?: Visibility; title?: string; target?: string; expires_at?: string | null }) {
    return call<Item>('PATCH', '/api/items/' + encodeURIComponent(slug), JSON.stringify(patch));
  },
  remove(slug: string) {
    return call<void>('DELETE', '/api/items/' + encodeURIComponent(slug));
  },
};

export function formatBytes(n: number): string {
  if (n < 1024) return `${n} B`;
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(1)} KiB`;
  return `${(n / 1024 / 1024).toFixed(1)} MiB`;
}

export function relativeTime(iso: string, now = Date.now()): string {
  const s = Math.round((now - new Date(iso).getTime()) / 1000);
  const fut = s < 0;
  const a = Math.abs(s);
  const v = a < 60 ? 'just now' : a < 3600 ? `${Math.floor(a / 60)} min` : a < 86400 ? `${Math.floor(a / 3600)} h` : `${Math.floor(a / 86400)} d`;
  if (v === 'just now') return v;
  return fut ? `in ${v}` : `${v} ago`;
}

export function absoluteTime(iso: string): string {
  return new Date(iso).toLocaleString(undefined, { dateStyle: 'medium', timeStyle: 'short' });
}

function shellWord(s: string): string {
  return /^[A-Za-z0-9._-]+$/.test(s) ? s : `'${s.replace(/'/g, `'\\''`)}'`;
}

/** The command that downloads a public item on a machine with nothing installed. */
export function fetchCommand(item: Item): string | null {
  if (item.visibility !== 'public') return null;
  if (item.kind === 'paste' && /sh|bash|text\/x-sh|plain/.test(item.content_type ?? '')) return `curl -fsSL ${item.url} | bash`;
  if (item.kind === 'file') return `curl -fsSL -o ${shellWord(item.filename || item.slug)} ${item.url}`;
  return `curl -fsSL ${item.url}`;
}
