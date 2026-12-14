import { fetchCommand, formatBytes, type Item } from './api';

const base: Item = {
  slug: 'setup', kind: 'paste', visibility: 'public', size: 10, hits: 0, created_by: 'human:c',
  created_at: '2026-12-13T00:00:00Z', updated_at: '2026-12-13T00:00:00Z', url: 'https://short.example/setup', expired: false,
  content_type: 'text/plain; charset=utf-8',
};

test('public paste gets a curl | bash command', () => {
  expect(fetchCommand(base)).toBe('curl -fsSL https://short.example/setup | bash');
});

test('protected items get no anonymous command', () => {
  expect(fetchCommand({ ...base, visibility: 'protected' })).toBeNull();
});

test('file names are shell-quoted', () => {
  expect(fetchCommand({ ...base, kind: 'file', filename: "it's.tar" })).toBe("curl -fsSL -o 'it'\\''s.tar' https://short.example/setup");
});

test('formatBytes', () => {
  expect(formatBytes(512)).toBe('512 B');
  expect(formatBytes(2048)).toBe('2.0 KiB');
});
