import { useCallback, useEffect, useMemo, useState } from 'react';
import { VStack, HStack } from '@astryxdesign/core/Layout';
import { Heading, Text } from '@astryxdesign/core/Text';
import { Button } from '@astryxdesign/core/Button';
import { Banner } from '@astryxdesign/core/Banner';
import { Card } from '@astryxdesign/core/Card';
import { Spinner } from '@astryxdesign/core/Spinner';
import { TextInput } from '@astryxdesign/core/TextInput';
import { TextArea } from '@astryxdesign/core/TextArea';
import { FileInput } from '@astryxdesign/core/FileInput';
import { SegmentedControl, SegmentedControlItem } from '@astryxdesign/core/SegmentedControl';
import { Switch } from '@astryxdesign/core/Switch';
import { Table, pixel, type TableColumn } from '@astryxdesign/core/Table';
import { Token } from '@astryxdesign/core/Token';
import { Badge } from '@astryxdesign/core/Badge';
import { Link } from '@astryxdesign/core/Link';
import { EmptyState } from '@astryxdesign/core/EmptyState';
import { AlertDialog } from '@astryxdesign/core/AlertDialog';
import { api, errorMessage, fetchCommand, formatBytes, relativeTime, absoluteTime, type Item, type Kind, type Session, type Visibility } from './api';

type Row = Item & Record<string, unknown>;

const kindColor: Record<Kind, 'blue' | 'teal' | 'purple'> = { link: 'blue', paste: 'teal', file: 'purple' };

export function App() {
  const [session, setSession] = useState<Session | null>(null);
  const [error, setError] = useState<string | null>(null);
  useEffect(() => {
    api.session().then(setSession).catch((e) => setError(errorMessage(e)));
  }, []);
  return (
    <div style={{ maxWidth: 1180, margin: '0 auto', padding: '24px 20px 48px' }}>
      <VStack gap={5}>
        <HStack gap={3} justify="between" align="center" wrap="wrap">
          <VStack gap={0.5}>
            <Heading level={1}>Short</Heading>
            <Text type="supporting" color="secondary">Links, pastes and files on {location.host}</Text>
          </VStack>
          {session && <Text type="supporting" color="secondary">Signed in as {session.name || session.subject}{session.read_only ? ' (read only)' : ''}</Text>}
        </HStack>
        {error && <Banner status="error" title="Couldn’t load your session" description={error} />}
        {!session && !error && <Spinner label="Signing in" />}
        {session && <Workspace session={session} />}
      </VStack>
    </div>
  );
}

function Workspace({ session }: { session: Session }) {
  const [items, setItems] = useState<Item[] | null>(null);
  const [total, setTotal] = useState(0);
  const [query, setQuery] = useState('');
  const [error, setError] = useState<string | null>(null);
  const [created, setCreated] = useState<Item | null>(null);

  const load = useCallback(() => {
    api
      .list({ q: query, limit: 200 })
      .then((r) => {
        setItems(r.items);
        setTotal(r.total);
      })
      .catch((e) => setError(errorMessage(e)));
  }, [query]);
  useEffect(() => {
    const t = window.setTimeout(load, 200);
    return () => window.clearTimeout(t);
  }, [load]);

  return (
    <VStack gap={5}>
      {!session.read_only && (
        <CreatePanel
          session={session}
          onCreated={(it) => {
            setCreated(it);
            load();
          }}
        />
      )}
      {created && <CreatedBanner item={created} onClose={() => setCreated(null)} />}
      {error && <Banner status="error" title="Something went wrong" description={error} />}
      <ItemsTable items={items} total={total} query={query} onQuery={setQuery} readOnly={session.read_only} onChanged={load} onError={setError} />
    </VStack>
  );
}

function CreatedBanner({ item, onClose }: { item: Item; onClose: () => void }) {
  const cmd = fetchCommand(item);
  return (
    <Card padding={4}>
      <VStack gap={2}>
        <HStack gap={2} justify="between" align="center">
          <HStack gap={2} align="center">
            <Badge variant="success" label="Created" />
            <Text weight="semibold">{item.url}</Text>
          </HStack>
          <HStack gap={2}>
            <CopyButton text={item.url} label="Copy URL" />
            <Button size="sm" variant="ghost" label="Dismiss" onClick={onClose} />
          </HStack>
        </HStack>
        {cmd && <code className="curl">{cmd}</code>}
        {item.visibility === 'protected' && <Text type="supporting" color="secondary">Protected: only signed-in people and agents with the short MCP can read it.</Text>}
      </VStack>
    </Card>
  );
}

function CopyButton({ text, label = 'Copy' }: { text: string; label?: string }) {
  const [done, setDone] = useState(false);
  return (
    <Button
      size="sm"
      variant="secondary"
      label={done ? 'Copied' : label}
      onClick={() => {
        void navigator.clipboard.writeText(text).then(() => {
          setDone(true);
          window.setTimeout(() => setDone(false), 1500);
        });
      }}
    />
  );
}

export function CreatePanel({ session, onCreated }: { session: Session; onCreated: (it: Item) => void }) {
  const [kind, setKind] = useState<Kind>('link');
  const [isPublic, setPublic] = useState(false);
  const [target, setTarget] = useState('');
  const [content, setContent] = useState('');
  const [file, setFile] = useState<File | null>(null);
  const [slug, setSlug] = useState('');
  const [title, setTitle] = useState('');
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const slugOk = slug === '' || new RegExp(session.slug_pattern).test(slug);
  const ready = slugOk && (kind === 'link' ? target.trim() !== '' : kind === 'paste' ? content !== '' : file !== null);

  const submit = async () => {
    setBusy(true);
    setError(null);
    const visibility: Visibility = isPublic ? 'public' : 'protected';
    try {
      const it =
        kind === 'file'
          ? await api.upload(file as File, { visibility, slug, title })
          : await api.create({ kind, visibility, slug: slug || undefined, title: title || undefined, target: kind === 'link' ? target.trim() : undefined, content: kind === 'paste' ? content : undefined });
      onCreated(it);
      setTarget('');
      setContent('');
      setFile(null);
      setSlug('');
      setTitle('');
    } catch (e) {
      setError(errorMessage(e));
    } finally {
      setBusy(false);
    }
  };

  return (
    <Card padding={5}>
      <VStack gap={4}>
        <HStack gap={3} justify="between" align="center" wrap="wrap">
          <Heading level={2}>New item</Heading>
          <SegmentedControl label="Kind" value={kind} onChange={(v) => setKind(v as Kind)}>
            <SegmentedControlItem value="link" label="Link" />
            <SegmentedControlItem value="paste" label="Paste" />
            <SegmentedControlItem value="file" label="File" />
          </SegmentedControl>
        </HStack>
        {kind === 'link' && <TextInput type="url" label="Destination URL" value={target} onChange={setTarget} placeholder="https://…" isRequired />}
        {kind === 'paste' && <TextArea label="Content" value={content} onChange={setContent} rows={10} hasSpellCheck={false} isRequired description="Served exactly as typed, as text/plain." />}
        {kind === 'file' && (
          <FileInput label="File" value={file} onChange={(f) => setFile(Array.isArray(f) ? (f[0] ?? null) : f)} maxSize={session.max_upload_bytes} description={`Up to ${formatBytes(session.max_upload_bytes)}.`} isRequired />
        )}
        <HStack gap={3} align="start" wrap="wrap">
          <TextInput
            label="Slug"
            isOptional
            value={slug}
            onChange={setSlug}
            width={260}
            placeholder="random"
            description="Letters, digits, . _ -"
            status={slugOk ? undefined : { type: 'error', message: 'Start with a letter or digit; only letters, digits, . _ -' }}
          />
          <TextInput label="Note" isOptional value={title} onChange={setTitle} width={360} />
        </HStack>
        <Switch
          label="Public"
          value={isPublic}
          onChange={setPublic}
          description={isPublic ? 'Anyone on the internet can fetch this at its URL, with no sign-in.' : 'Only signed-in people and agents with the short MCP can read it.'}
        />
        {error && <Banner status="error" title="Not created" description={error} />}
        <HStack gap={2} justify="end">
          <Button variant="primary" label={isPublic ? 'Create public item' : 'Create protected item'} isLoading={busy} isDisabled={!ready} onClick={() => void submit()} />
        </HStack>
      </VStack>
    </Card>
  );
}

function describe(it: Item): string {
  if (it.kind === 'link') return it.target ?? '';
  if (it.kind === 'file') return `${it.filename || 'file'} · ${formatBytes(it.size)}`;
  return `${formatBytes(it.size)} of text`;
}

function ItemsTable({ items, total, query, onQuery, readOnly, onChanged, onError }: {
  items: Item[] | null;
  total: number;
  query: string;
  onQuery: (q: string) => void;
  readOnly: boolean;
  onChanged: () => void;
  onError: (e: string | null) => void;
}) {
  const [busy, setBusy] = useState<string | null>(null);
  const [removing, setRemoving] = useState<Item | null>(null);

  const toggle = useCallback(
    async (it: Item) => {
      setBusy(it.slug);
      onError(null);
      try {
        await api.update(it.slug, { visibility: it.visibility === 'public' ? 'protected' : 'public' });
        onChanged();
      } catch (e) {
        onError(errorMessage(e));
      } finally {
        setBusy(null);
      }
    },
    [onChanged, onError],
  );

  const columns = useMemo<TableColumn<Row>[]>(
    () => [
      {
        key: 'slug',
        header: 'Item',
        width: pixel(380),
        renderCell: (it) => (
          <VStack gap={0.5}>
            <HStack gap={2} align="center">
              <Link href={it.url} weight="semibold" label={`Open ${it.slug}`}>
                /{it.visibility === 'protected' ? 'p/' : ''}{it.slug}
              </Link>
              {it.expired && <Badge variant="warning" label="Expired" />}
            </HStack>
            <span className="mono" style={{ color: '#52525b' }}>{describe(it)}</span>
            {it.title && <Text type="supporting" color="secondary">{it.title}</Text>}
          </VStack>
        ),
      },
      { key: 'kind', header: 'Kind', width: pixel(80), renderCell: (it) => <Token label={it.kind} color={kindColor[it.kind]} size="sm" /> },
      {
        key: 'visibility',
        header: 'Access',
        width: pixel(110),
        renderCell: (it) => <Badge variant={it.visibility === 'public' ? 'warning' : 'neutral'} label={it.visibility === 'public' ? 'Public' : 'Protected'} />,
      },
      { key: 'hits', header: 'Hits', width: pixel(60), align: 'end', renderCell: (it) => String(it.hits) },
      {
        key: 'created_at',
        header: 'Created',
        width: pixel(150),
        renderCell: (it) => (
          <VStack gap={0.5}>
            <span title={absoluteTime(it.created_at)}>{relativeTime(it.created_at)}</span>
            <Text type="supporting" color="secondary">{it.created_by.replace(/^(human|agent|import):/, '')}</Text>
          </VStack>
        ),
      },
      {
        key: 'actions',
        header: 'Actions',
        width: pixel(300),
        renderCell: (it) => {
          const cmd = fetchCommand(it);
          return (
            <HStack gap={2} wrap="wrap">
              <CopyButton text={it.url} label="Copy URL" />
              {cmd && <CopyButton text={cmd} label="Copy curl" />}
              {!readOnly && (
                <>
                  <Button size="sm" variant="secondary" label={it.visibility === 'public' ? 'Make protected' : 'Make public'} isLoading={busy === it.slug} onClick={() => void toggle(it)} />
                  <Button size="sm" variant="secondary" label="Delete" onClick={() => setRemoving(it)} />
                </>
              )}
            </HStack>
          );
        },
      },
    ],
    [busy, readOnly, toggle],
  );

  return (
    <VStack gap={3}>
      <HStack gap={3} justify="between" align="end" wrap="wrap">
        <Heading level={2}>Items {items ? <Text type="body" color="secondary">({total})</Text> : null}</Heading>
        <TextInput type="search" label="Search" isLabelHidden placeholder="Search slug, note, URL or filename" value={query} onChange={onQuery} width={340} hasClear />
      </HStack>
      {!items && <Spinner label="Loading items" />}
      {items && items.length === 0 && <EmptyState title={query ? 'Nothing matches' : 'No items yet'} description={query ? 'Try a different search.' : 'Create a link, paste or file above.'} />}
      {items && items.length > 0 && <Table<Row> columns={columns} data={items as Row[]} idKey="slug" density="compact" dividers="rows" verticalAlign="top" />}
      <AlertDialog
        isOpen={removing !== null}
        onOpenChange={(o) => !o && setRemoving(null)}
        title={`Delete /${removing?.slug ?? ''}?`}
        description="The URL stops working immediately. This cannot be undone."
        actionLabel="Delete"
        actionVariant="destructive"
        onAction={async () => {
          if (!removing) return;
          try {
            await api.remove(removing.slug);
            onChanged();
          } catch (e) {
            onError(errorMessage(e));
          }
          setRemoving(null);
        }}
      />
    </VStack>
  );
}
