"use client";

import { useState, useEffect, useCallback } from 'react';
import { Plus, Trash2, Pencil, X, Cloud, Save, Cable, Database, Loader2, MoreHorizontal, TriangleAlert } from 'lucide-react';
import {
    StorageConnection,
    StorageConnectionConfig,
    StorageConnectionInput,
    listStorageConnections, createStorageConnection, updateStorageConnection, deleteStorageConnection,
    testStorageConnection, testDraftStorageConnection,
} from '@/lib/api';
import { confirmDialog } from '@/components/ui/ConfirmDialog';
import { toast } from '@/components/ui/Toast';
import Switch from '@/components/ui/Switch';
import HelpPanel, { HelpPanelButton, useHelpPanel, type HelpEntry } from '@/components/ui/HelpPanel';
import SettingsPage from '@/components/settings/SettingsPage';
import {
    useConnectionTest, readConnTest, CONN_TEST_TIMEOUT_MS, type ConnTestResult,
} from '@/lib/connectionTest';
import { TestConnectionButton, ConnectionTestNote } from '@/components/ui/ConnectionTest';
import ModalPanel from '@/components/ui/ModalPanel';
import SettingsCard from '@/components/settings/SettingsCard';
import Menu from '@/components/ui/Menu';
import EmptyState from '@/components/ui/EmptyState';
import { RowList, Row } from '@/components/ui/RowList';
import '@/styles/settings-storage.css';

// editing holds a StorageConnection plus a transient secret. The list never
// carries the secret (secretSet only); a save sends secretAccessKey only when
// the operator typed one, so a blank field keeps the stored credential.
type EditingConnection = StorageConnection & { secretAccessKey?: string };

const EMPTY: EditingConnection = {
    id: 0,
    name: '',
    provider: 's3',
    config: { endpoint: '', region: '', bucket: '', forcePathStyle: true, prefix: '' },
    accessKey: '',
    secretAccessKey: '',
    secretSet: false,
};

// The plain-text s3 config fields, in display order (the secret is handled
// separately below).
const S3_FIELDS: { key: 'endpoint' | 'region' | 'bucket' | 'prefix'; label: string; placeholder?: string }[] = [
    { key: 'endpoint', label: 'Endpoint', placeholder: 'https://fsn1.your-objectstorage.com' },
    { key: 'region', label: 'Region', placeholder: 'us-east-1' },
    { key: 'bucket', label: 'Bucket' },
    { key: 'prefix', label: 'Prefix (optional)' },
];

// Six fields, four of whose right answers depend entirely on which provider you
// are pointing at, and no two providers agree. That is a page of explanation
// rather than a tooltip, which is what the slide-out panel is for.
const HELP: HelpEntry[] = [
    {
        field: 'Name',
        body: (
            <>
                Yours to choose, and the only part users of this connection see. Other screens
                reference it by name, so something that says where it is beats something that says
                what it is for: <code>hetzner-fsn1</code> outlives <code>backups</code>.
            </>
        ),
    },
    {
        field: 'Endpoint',
        body: (
            <>
                The S3 API address, with the scheme and no bucket in it.
                <br />
                <strong>Cloudflare R2:</strong> <code>https://&lt;account-id&gt;.r2.cloudflarestorage.com</code>.
                The account id is in the R2 dashboard, top right, and in the S3 API URL R2 shows you.
                <br />
                <strong>Hetzner:</strong> <code>https://fsn1.your-objectstorage.com</code> (or nbg1, hel1).
                <br />
                <strong>AWS S3:</strong> leave it empty and set the region instead.
            </>
        ),
    },
    {
        field: 'Region',
        body: (
            <>
                <strong>R2:</strong> <code>auto</code>. R2 has no regions; the signature still needs a
                value and this is the one it expects.
                <br />
                <strong>Hetzner:</strong> the location in the endpoint, e.g. <code>fsn1</code>.
                <br />
                <strong>AWS:</strong> the real one, e.g. <code>eu-central-1</code>. Getting it wrong
                is a signature failure, not a redirect.
            </>
        ),
    },
    {
        field: 'Bucket',
        body: (
            <>
                An existing bucket. Nothing here creates one, and a bucket that does not exist fails
                the test with a message about the key rather than the bucket, which is a confusing
                twenty minutes.
            </>
        ),
    },
    {
        field: 'Prefix',
        body: (
            <>
                Optional path inside the bucket, e.g. <code>dylaris/</code>. Use it to share a bucket
                with something else. Everything this connection writes lands under it, and changing
                it later does not move what is already there.
            </>
        ),
    },
    {
        field: 'Access key ID and secret access key',
        body: (
            <>
                <strong>R2:</strong> R2 dashboard, Manage API tokens, create an{' '}
                <em>Account API token</em> with Object Read and Write. It shows an Access Key ID and
                a Secret Access Key once — those two, not the token value above them.
                <br />
                <strong>Hetzner:</strong> the S3 credentials from the project&apos;s security page.
                <br />
                The secret is encrypted before it is stored and no screen ever shows it again. Leave
                it blank on an edit to keep the one already stored.
            </>
        ),
    },
    {
        field: 'Force path style',
        body: (
            <>
                Whether the bucket goes in the path (<code>endpoint/bucket/key</code>) or in the
                hostname (<code>bucket.endpoint/key</code>).
                <br />
                <strong>ON</strong> for Hetzner and most self-hosted S3 (MinIO, Ceph).
                <br />
                <strong>OFF</strong> for Cloudflare R2 and AWS S3.
                <br />
                Wrong either way looks like a DNS or a 404 error rather than a setting.
            </>
        ),
    },
];

export default function StorageConnectionsTab() {
    const [connections, setConnections] = useState<StorageConnection[]>([]);
    const [loading, setLoading] = useState(true);
    const [loadError, setLoadError] = useState('');
    const [editing, setEditing] = useState<EditingConnection | null>(null);
    const [saving, setSaving] = useState(false);
    const [testingId, setTestingId] = useState<number | null>(null);
    // The verdict of the last row test, and which row it belongs to. One at a
    // time on purpose: a list of stale green ticks is worse than none.
    const [rowResult, setRowResult] = useState<{ id: number; result: ConnTestResult } | null>(null);

    // The verdict stays on screen inside the dialog rather than in a toast: it
    // is the thing being read while the fields next to it are corrected, and a
    // toast that has already faded is no help to that.

    const help = useHelpPanel();

    const reload = useCallback(async () => {
        setLoading(true);
        const res = await listStorageConnections();
        if (res.success && res.connections) { setConnections(res.connections); setLoadError(''); }
        else if (!res.success) setLoadError('Could not load the storage connections.');
        setLoading(false);
    }, []);

    useEffect(() => { reload(); }, [reload]);

    const setConfig = (patch: Partial<StorageConnectionConfig>) => {
        setEditing(prev => (prev ? { ...prev, config: { ...prev.config, ...patch } } : prev));
        // Any edit invalidates the verdict above it. Leaving a green "OK" next
        // to a changed endpoint is worse than showing nothing.
        draftTest.clear();
    };

    const payloadFor = (c: EditingConnection): StorageConnectionInput => {
        const payload: StorageConnectionInput = {
            name: c.name.trim(),
            provider: 's3',
            config: {
                endpoint: c.config.endpoint ?? '',
                region: c.config.region ?? '',
                bucket: c.config.bucket ?? '',
                forcePathStyle: !!c.config.forcePathStyle,
                prefix: c.config.prefix ?? '',
            },
            accessKey: c.accessKey ?? '',
        };
        // Write-only: only send the secret when the operator typed a new one.
        if (c.secretAccessKey) payload.secretAccessKey = c.secretAccessKey;
        return payload;
    };

    const handleSave = async () => {
        if (!editing) return;
        if (!editing.name.trim()) { toast('Name is required.', false); return; }
        const payload = payloadFor(editing);

        setSaving(true);
        let res = editing.id === 0
            ? await createStorageConnection(payload)
            : await updateStorageConnection(editing.id, payload);
        setSaving(false);
        // Moving a connection in use repoints everything on it without copying
        // a file, so Core asks for a confirmation first.
        if (!res.success && 'code' in res && res.code === 'connection_in_use') {
            const ok = await confirmDialog({
                title: 'Move this connection?',
                message: `${res.message ?? ''}\n\nSave only if the files are already at the new location.`,
                confirmLabel: 'Save anyway',
                focusCancel: true,
            });
            if (!ok) return;
            setSaving(true);
            res = await updateStorageConnection(editing.id, { ...payload, relocate: true });
            setSaving(false);
        }
        if (res.success) {
            toast('Connection saved.');
            setEditing(null);
            draftTest.clear();
            reload();
        } else {
            // Show what the server said: a duplicate name and a connection that
            // no longer exists are both actionable and both look identical
            // behind a bare "Save failed."
            toast(res.message || 'Save failed.', false);
        }
    };

    // Test what is on screen, before it is committed. Saving first and testing
    // afterwards was the only order available, and a saved-but-wrong connection
    // is a thing other screens can already select.
    // The unsaved connection in the dialog. Shared lifecycle, so the button
    // greys out while it runs and the verdict says whether the endpoint
    // answered at all - a wrong endpoint and a wrong secret key are different
    // problems, and the key is what people retype first.
    const draftTest = useConnectionTest(useCallback(async (signal: AbortSignal) => {
        if (!editing) return readConnTest({ success: false, message: 'Nothing to test.' }, '');
        const res = await testDraftStorageConnection({ ...payloadFor(editing), id: editing.id }, signal);
        return readConnTest(res, 'Connection OK: write, read and delete all succeeded.');
    }, [editing]));

    const handleDelete = async (id: number) => {
        if (!(await confirmDialog({ title: 'Delete storage connection', message: 'Delete this storage connection? Features that reference it will fall back to their inline configuration.' }))) return;
        const res = await deleteStorageConnection(id);
        if (res.success) reload();
        else toast(res.message || 'Delete failed.', false);
    };

    // A saved row is tested in place. The verdict lands under the row rather
    // than in a toast: "reached, but the bucket does not exist" is a sentence
    // to read twice, and a toast takes it away while it is still being read.
    const handleTest = async (id: number) => {
        setTestingId(id);
        setRowResult(null);
        const controller = new AbortController();
        const timer = setTimeout(() => controller.abort(), CONN_TEST_TIMEOUT_MS);
        try {
            const res = await testStorageConnection(id, controller.signal);
            setRowResult({ id, result: readConnTest(res, 'Connection OK: write, read and delete all succeeded.') });
        } catch {
            setRowResult({
                id,
                result: {
                    severity: 'error', stage: 'timeout', heading: 'No answer',
                    message: `No answer within ${Math.round(CONN_TEST_TIMEOUT_MS / 1000)} seconds, so the test was stopped.`,
                },
            });
        } finally {
            clearTimeout(timer);
            setTestingId(null);
        }
    };

    if (loading) return <SettingsPage title="Storage connections" icon={Database} loading>{null}</SettingsPage>;

    return (
        <SettingsPage
            title="Storage connections"
            icon={Database}
            description="Define an S3 connection once, by name, and reuse it across core storage, modpacks and backups. The secret is encrypted at rest and never leaves the server."
        >

            <SettingsCard
                title="Connections"
                bodySpacing="none"
                actions={
                    <button onClick={() => { setEditing({ ...EMPTY }); draftTest.clear(); }} className="btn btn-primary btn-sm">
                        <Plus size={12} /> Add connection
                    </button>
                }
            >
                {loadError ? (
                    <EmptyState
                        bare
                        tone="error"
                        icon={<TriangleAlert size={20} />}
                        title="Storage connections could not be loaded"
                        description={loadError}
                        action={<button type="button" onClick={() => { reload(); }} className="btn btn-secondary btn-sm">Retry</button>}
                    />
                ) : connections.length === 0 ? (
                    <EmptyState
                        bare
                        icon={<Cloud size={20} />}
                        title="No storage connections yet"
                        description="Add one to reuse the same S3 credentials in several places."
                    />
                ) : (
                    <RowList label="Storage connections">
                        {connections.map(c => (
                            <Row
                                key={c.id}
                                leading={<Cloud size={16} className="text-(--accent-light)" />}
                                title={
                                    <>
                                        {c.name}
                                        {!c.secretSet && <span className="badge badge-warning ml-2 align-middle">no secret</span>}
                                    </>
                                }
                                meta={`${c.provider}${c.config.bucket ? ` · ${c.config.bucket}` : ''}`}
                                actions={
                                    <>
                                        <button
                                            onClick={() => handleTest(c.id)}
                                            className="btn btn-secondary btn-sm disabled:opacity-40 disabled:cursor-not-allowed"
                                            disabled={testingId !== null}
                                            aria-busy={testingId === c.id}
                                        >
                                            {testingId === c.id
                                                ? <Loader2 size={12} className="animate-spin" />
                                                : <Cable size={12} />}
                                            {testingId === c.id ? 'Testing…' : 'Test'}
                                        </button>
                                        <Menu
                                            trigger={
                                                <button type="button" className="app-icon-btn" aria-label={`Actions for ${c.name}`}>
                                                    <MoreHorizontal size={16} />
                                                </button>
                                            }
                                            items={[
                                                { label: 'Edit', icon: <Pencil size={14} />, onSelect: () => { setEditing({ ...c }); draftTest.clear(); } },
                                                { type: 'separator' },
                                                { label: 'Delete', icon: <Trash2 size={14} />, danger: true, onSelect: () => handleDelete(c.id) },
                                            ]}
                                        />
                                    </>
                                }
                            />
                        ))}
                    </RowList>
                )}

                {rowResult && (
                    <div className="set-sto-notes">
                        <div className="space-y-2">
                            <div className="srv-label">{connections.find(c => c.id === rowResult.id)?.name ?? 'Connection'}</div>
                            <ConnectionTestNote result={rowResult.result} />
                        </div>
                    </div>
                )}
            </SettingsCard>

            {editing && (
                <div className="modal-overlay animate-fade-in" onClick={() => setEditing(null)}>
                    <ModalPanel onClose={() => setEditing(null)}
                        className="modal-with-help"
                        onClick={e => e.stopPropagation()}
                    >
                        <div className="modal-panel w-full lg:max-w-lg flex flex-col min-h-0">
                            <div className="modal-header flex items-center justify-between gap-2">
                                <h3 className="modal-title">{editing.id === 0 ? 'New connection' : 'Edit connection'}</h3>
                                <div className="flex items-center gap-1">
                                    <HelpPanelButton open={help.open} onToggle={help.toggle} label="Show field help" />
                                    <button onClick={() => setEditing(null)} aria-label="Close" className="p-1 text-(--base-06) hover:text-(--base-09)">
                                        <X size={16} />
                                    </button>
                                </div>
                            </div>
                            <div className="modal-body space-y-4 overflow-y-auto">
                                <div className="form-group">
                                    <label className="input-label">Name</label>
                                    <input
                                        type="text"
                                        value={editing.name}
                                        onChange={e => { setEditing({ ...editing, name: e.target.value }); }}
                                        className="input-field"
                                        placeholder="hetzner-fsn1"
                                    />
                                </div>

                                {S3_FIELDS.map(f => (
                                    <div key={f.key} className="form-group">
                                        <label className="input-label">{f.label}</label>
                                        <input
                                            type="text"
                                            value={editing.config[f.key] ?? ''}
                                            onChange={e => setConfig({ [f.key]: e.target.value })}
                                            className="input-field font-mono"
                                            placeholder={f.placeholder}
                                        />
                                    </div>
                                ))}

                                <div className="form-group">
                                    <label className="input-label">Access key ID</label>
                                    <input
                                        type="text"
                                        value={editing.accessKey}
                                        onChange={e => { setEditing({ ...editing, accessKey: e.target.value }); draftTest.clear(); }}
                                        className="input-field font-mono"
                                        autoComplete="off"
                                    />
                                </div>

                                <div className="form-group">
                                    <label className="input-label">Secret access key</label>
                                    <input
                                        type="password"
                                        value={editing.secretAccessKey ?? ''}
                                        onChange={e => { setEditing({ ...editing, secretAccessKey: e.target.value }); draftTest.clear(); }}
                                        className="input-field font-mono"
                                        autoComplete="new-password"
                                        placeholder={editing.secretSet ? 'Leave blank to keep the stored secret' : ''}
                                    />
                                </div>

                                <div className="flex items-center justify-between gap-4">
                                    <div>
                                        <label className="input-label mb-0">Force path style</label>
                                        <p className="text-xs text-(--base-06) mt-0.5">ON for Hetzner and MinIO. OFF for Cloudflare R2 and AWS S3.</p>
                                    </div>
                                    <Switch
                                        checked={!!editing.config.forcePathStyle}
                                        onChange={v => setConfig({ forcePathStyle: v })}
                                        ariaLabel="Force path style"
                                    />
                                </div>

                                <ConnectionTestNote result={draftTest.result} />
                            </div>
                            <div className="modal-footer">
                                <TestConnectionButton
                                    test={draftTest}
                                    label="Test"
                                    className="mr-auto"
                                    blockedReason={saving ? 'A save is in flight.' : null}
                                />
                                <button onClick={() => setEditing(null)} className="btn btn-secondary">Cancel</button>
                                <button onClick={handleSave} className="btn btn-primary" disabled={saving}>
                                    <Save size={13} /> {saving ? 'Saving…' : 'Save'}
                                </button>
                            </div>
                        </div>

                        <HelpPanel
                            open={help.open}
                            onClose={help.close}
                            title="What goes where"
                            entries={HELP}
                            footer={
                                <>
                                    The test writes a small file, reads it back, compares it and deletes it
                                    again. Anything less would pass on a bucket you can write to and not read
                                    from, which is a backup you cannot restore.
                                </>
                            }
                        />
                    </ModalPanel>
                </div>
            )}
        </SettingsPage>
    );
}
