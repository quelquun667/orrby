/*
 * An in-memory implementation of the whole API, for `npm run dev:mock` and
 * for tests, until the Go backend serves the same contract (types.ts).
 *
 * State lives in sessionStorage so a reload keeps "setup done" and the
 * session; a new tab starts fresh. Passwords are stored in clear text there:
 * this is a mock, never a model for the real thing.
 *
 * Demo data: the setup code is `K7QM-4XJ2-PR8T`; setup creates the admin you
 * chose plus two local users, `camille` and `sami`, both with the password
 * `orrby-demo-1234`.
 */
import { mockTasks } from './mock-tasks.ts';
import { MockLinks, linkPermissionOf, type LinkCaller } from './mock-links.ts';
import { accountRule, normalizeSetupCode, validateUsername } from '#lib/auth/rules.ts';
import { addressInvalid, normalizeAddress } from '#lib/admin/address.ts';
import { mockAccountPassword } from './mock-passwords.ts';
import { ApiError } from './client.ts';
import { withConfirmDemo, type ConfirmDemo } from './mock-confirm.ts';
import { mockDirectory } from './mock-directory.ts';
import { entraDemoSettings, type EntraDemo } from './mock-entra.ts';
import { mockServerBackup, type BackupDemo, type RestoreDemo } from '#lib/serverbackup/mock.ts';
import type { BackupAlert } from '#lib/serverbackup/types.ts';
import { createMockTeams } from './mock-teams/index.ts';
import { isBucketName } from '#lib/setup/model.ts';
import { categoryOfMime } from '#lib/home/model.ts';
import * as tree from './mock-files.ts';
import * as crypt from './mock-crypt.ts';
import * as hist from './mock-history.ts';
import * as mnt from './mock-mounts.ts';
import { mockPreviewUrl } from './mock-previews.ts';
import * as store from './mock-storage.ts';
import { createMockMyData } from '#lib/account/data/mock.ts';
import * as upd from './mock-updates.ts';
import * as zone from './mock-serverzone.ts';
import * as v02 from './mock-v02.ts';
import * as v02b from './mock-v02b.ts';
import { FILE_CATEGORIES } from './types.ts';
import type {
	AddMountRequest,
	ApplyAddonsRequest,
	CategoryUsage,
	HistoryRestoreRequest,
	HomeLayoutRequest,
	RecentFile,
	StorageAge,
	AdminStorage,
	FilesEncryption,
	FilesEncryptionStart,
	StorageMove,
	StorageMoveCheck,
	StorageMoveStart,
	StorageMoveTarget,
	Api,
	CopyRequest,
	CopyResponse,
	CreateFolderRequest,
	CreateLinkRequest,
	LinkKind,
	ThumbnailSize,
	UpdateLinkRequest,
	CreateUserRequest,
	FileNode,
	FieldErrors,
	LinkCreationDefault,
	LoginRequest,
	Mount,
	RemoveMountRequest,
	RescanMountRequest,
	S3Config,
	S3KeysRequest,
	SetupCheckupRequest,
	SetupRequest,
	Space,
	ContentAs,
	StorageMode,
	TestStorageRequest,
	UpdateMountRequest,
	UpdateNodeRequest,
	UpdateUserRequest,
	User,
	VaultResetRequest
} from './types.ts';

export const MOCK_LATENCY_MS = 300;
/**
 * Like the server: 5 failed logins are allowed in a window of 15 minutes,
 * counted from the first failure. The 6th attempt answers 429 with the rest
 * of the window as `Retry-After`.
 */
export const LOGIN_MAX_FAILURES = 5;
export const LOGIN_WINDOW_SECONDS = 15 * 60;
export const MOCK_DEMO_PASSWORD = 'orrby-demo-1234';
/** The code the real server would print in its logs. */
export const MOCK_SETUP_CODE = 'K7QM-4XJ2-PR8T';

const STATE_KEY = 'orrby.mock.v1';
const GB = 1024 ** 3;
const DAY = 24 * 60 * 60 * 1000;

export const MOCK_MOUNTS: Mount[] = [
	{ path: '/mnt/photos', name: 'photos', readOnlyFs: false },
	{ path: '/mnt/media', name: 'media', readOnlyFs: false },
	{ path: '/mnt/documents', name: 'documents', readOnlyFs: false },
	// A disk that is mounted read-only on the server, and the data folder itself.
	{ path: '/mnt/archive-usb', name: 'archive-usb', readOnlyFs: true },
	{ path: '/mnt/orrby-data', name: 'orrby-data', readOnlyFs: false, problem: 'is_data' },
	// A folder the server user may not read.
	{ path: '/mnt/private', name: 'private', readOnlyFs: false, problem: 'denied' }
];

type StoredUser = User & { password: string };

interface State {
	done: boolean;
	/** The storage mode chosen at setup. In `mounted` nobody has a personal space. */
	mode: StorageMode;
	/** The backend chosen at setup, its S3 settings and the vault (mock-storage.ts). */
	storage: store.MockStorage;
	users: StoredUser[];
	nextId: number;
	sessionUserId: number | null;
	failures: number;
	/** Epoch ms of the first failure of the current window. */
	windowStart: number;
	/** The files of every personal space (a space has the id of its owner) and of the mounted ones. */
	files: tree.FilesState;
	/** The mounted spaces (phase 3bis). */
	mounts: mnt.MockMounts;
	/** Admin setting `homeDiskForQuotaUsers`; absent in older stored states: off. */
	homeDiskForQuotaUsers?: boolean;
	/** Admin setting `linkCreation`; absent in older stored states: everyone. */
	linkCreation?: LinkCreationDefault;
	/** Admin setting `personalExport`; absent in older stored states: on (a personal server). */
	personalExport?: boolean;
	/** 1.8: the address saved in Administration > Security (`base_url`); absent: none. */
	baseUrlSaved?: string;
	/** 1.2: the check for a new version (mock-updates.ts); absent: the demo's default. */
	updates?: upd.MockUpdates;
	/** 1.15 (#168): the server's time zone setting, `machine` or a name (mock-serverzone.ts); absent: the demo's. */
	timeZone?: string;
	/** 1.15 (#168): an administrator has chosen the zone (a PATCH of `timeZone`, the value kept included). */
	timeZoneChosen?: boolean;
	/** Addons, favorites (mock-v02.ts); absent in older stored states: the demo. */
	v02?: v02.V02State;
	/** Home layouts, content hashes (mock-v02b.ts); absent in older stored states: none. */
	v02b?: v02b.V02bState;
	/** Version history (mock-history.ts); written on the first history call of a space. */
	history?: hist.MockHistory;
}

/** The address `ORRBY_BASE_URL` gives the `&address=env` demo. */
const DEMO_ENV_ADDRESS = 'https://files.example.com';
/** The address the demo saved, for `&address=env` (it takes no effect) and `&address=other`. */
const DEMO_SAVED_ADDRESS = 'https://drive.example.org';

/** What the mock answers for the address, from its state: ORRBY_BASE_URL wins over the saved address. */
function addressFields(state: State, demo: MockOptions['demoAddress']) {
	const fromEnv = demo === 'env';
	const saved = state.baseUrlSaved ?? (demo === undefined ? '' : DEMO_SAVED_ADDRESS);
	return {
		baseUrl: fromEnv ? DEMO_ENV_ADDRESS : saved,
		baseUrlSaved: saved,
		baseUrlFromEnv: fromEnv
	};
}

/** The overview carries `backup_alert`, read from the backup mock (1.4). */
function withBackupAlert<T extends Api['teams']>(teams: T, alert: () => BackupAlert | null): T {
	return {
		...teams,
		overview: {
			...teams.overview,
			get: async () => ({ ...(await teams.overview.get()), backup_alert: alert() })
		}
	};
}

export interface MockOptions {
	/** #329: the sensitive actions ask a confirmation first (mock-confirm.ts): `password`, `code` (two-step sign-in) or `sso`. */
	demoConfirm?: ConfirmDemo;
	/** Where the state lives. Defaults to sessionStorage, or memory if it is unavailable. */
	storage?: Pick<Storage, 'getItem' | 'setItem'>;
	latencyMs?: number;
	/** The clock, in epoch ms. */
	now?: () => number;
	/** Runs setup on the first call: "ready" leaves the admin signed in, "login" signed out. */
	preset?: 'ready' | 'login';
	/**
	 * With a preset, the storage the demo is set up with: local (default), S3,
	 * or S3 with its vault locked (the "Vault locked" banner and its reset).
	 */
	demoStorage?: 'local' | 's3' | 's3-locked' | 's3-down';
	/**
	 * With a preset, mounted spaces in each state: photos (ready, shared),
	 * media (scanning), documents (offline), archive (read-only, partial watch).
	 */
	demoMounts?: boolean;
	/**
	 * With a preset, a failing component: `error` (adding one that needs Tools
	 * ends in the `error` state) or `busy` (the first apply answers 409).
	 */
	/** `?mock=access` (1.7.0): a ready server where Notes has a chosen rule. */
	demoAccess?: boolean;
	/** 1.11.0: the state of the Entra ID screens, `&mockEntra=` (mock-entra.ts). */
	demoEntra?: EntraDemo;
	demoAddons?:
		| 'error'
		| 'busy'
		| 'fail'
		| 'devices'
		| 'directory'
		| 'ntfsimport'
		| 'checking'
		| 'unneeded'
		| 'all';
	/**
	 * With a preset, Alex's old archives for the Storage page: old files,
	 * duplicates and a file still waiting for its hash (mock-v02b.ts).
	 */
	demoCleanup?: boolean;
	/**
	 * 1.8: Orrby's address, `&address=`: `env` (set by ORRBY_BASE_URL, with another one
	 * saved here) or `other` (saved, and not the page's: the banner of the app).
	 */
	demoAddress?: 'env' | 'other';
	/** 1.2: the check for a new version, `&update=` (mock-updates.ts). */
	demoUpdate?: upd.UpdateDemo;
	/** 1.4: the server backup, `&backup=` (serverbackup/mock.ts). */
	demoBackup?: BackupDemo;
	/** 1.15 (#168): the server's time zone, `&mockZone=` (mock-serverzone.ts). */
	demoZone?: zone.ZoneDemo;
	/** 1.4: the restore at setup, `&restore=` (serverbackup/mock.ts). */
	demoRestore?: RestoreDemo;
	/** 1.10.0: the state of the storage move the page opens in, `&mockMove=` (mock-storage.ts). */
	demoMove?: store.MoveDemo;
	/** 1.12.0: the state of the encryption of the files the page opens in, `&mockCrypt=` (mock-crypt.ts). */
	demoCrypt?: crypt.CryptDemo;
	/**
	 * Node ids hidden from the signed-in person by an access entry, for the
	 * version history routes only (the mock has no access entries): what hangs
	 * below them is out of reach too. Read at each call, so a test can fill it
	 * after creating the nodes.
	 */
	historyHidden?: ReadonlySet<string>;
}

const EMPTY_STATE: State = {
	done: false,
	mode: 'managed',
	storage: store.emptyStorage(),
	users: [],
	nextId: 1,
	sessionUserId: null,
	failures: 0,
	windowStart: 0,
	files: tree.emptyFiles(),
	mounts: mnt.emptyMounts()
};

/** The public part of a stored user: everything but the password. */
/** The mock's code step accepts any 6 digits. */
const MOCK_CODE = /^\d{6}$/;
/** The account waiting for its code (the mock keeps one sign-in at a time). */
let mockChallenge: number | null = null;
/** A plain square standing for the QR code in the mock. */
const MOCK_QR =
	'data:image/svg+xml;base64,' +
	btoa(
		'<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 29 29"><rect width="29" height="29" fill="#fff"/><path d="M4 4h7v7H4zM18 4h7v7h-7zM4 18h7v7H4zM13 13h3v3h-3z" fill="#000"/></svg>'
	);

function mockRecoveryCodes(): string[] {
	const alphabet = '23456789ABCDEFGHJKMNPQRSTUVWXYZ';
	const group = () =>
		Array.from({ length: 4 }, () => alphabet[Math.floor(Math.random() * alphabet.length)]).join(
			''
		);
	return Array.from({ length: 10 }, () => `${group()}-${group()}-${group()}`);
}

function toUser(stored: StoredUser, state: State): User {
	const user: Partial<StoredUser> = { ...stored };
	delete user.password;
	user.linkPermission = linkPermissionOf(
		stored.isAdmin,
		stored.linkPermission?.setting ?? 'default',
		state.linkCreation ?? 'everyone'
	);
	return user as User;
}

/**
 * True when disabling, demoting or deleting `target` would leave no active
 * administrator: it is an active admin and no other one is.
 */
export function leavesNoActiveAdmin(users: readonly User[], target: User): boolean {
	if (!target.isAdmin || target.disabled) return false;
	return !users.some((u) => u.id !== target.id && u.isAdmin && !u.disabled);
}

const SELF_ACTION = () =>
	new ApiError(409, 'self_action', 'You cannot do this to your own account');
const LAST_ADMIN = () =>
	new ApiError(409, 'last_admin', 'At least one active administrator must remain');

let memory: string | null = null;

/** sessionStorage, or memory where it is unavailable (tests, private windows). */
function defaultBacking(): Pick<Storage, 'getItem' | 'setItem'> {
	try {
		return globalThis.sessionStorage;
	} catch {
		return { getItem: () => memory, setItem: (_key, value) => void (memory = value) };
	}
}

function readState(storage: Pick<Storage, 'getItem' | 'setItem'>): State {
	const raw = storage.getItem(STATE_KEY);
	if (!raw) return structuredClone(EMPTY_STATE);
	const state = JSON.parse(raw) as State;
	// A state saved before the files existed.
	state.files ??= tree.emptyFiles();
	state.storage ??= store.emptyStorage();
	state.mounts ??= mnt.emptyMounts();
	return state;
}

/**
 * Whether the history addon is added, which makes it record the managed spaces
 * (the mock's catalogue does not list it yet: its row is read as stored). Before
 * the v0.2 state exists (a fresh `?mock=ready`), the demo's default says it:
 * the component is added.
 */
function keepsHistory(state: State): boolean {
	const addons = (state.v02 ?? v02.emptyV02(0)).addons;
	return addons.some((row) => row.id === 'history' && row.state === 'added');
}

/** The personal space of a user, the way the server shows it (usedBytes counts the trash). */
function spaceOf(state: State, user: StoredUser): Space {
	return {
		id: user.id,
		kind: 'personal',
		name: user.username,
		readOnly: false,
		access: 'full',
		usedBytes: tree.usedBytes(state.files, user.id),
		quotaBytes: user.quotaBytes,
		history: keepsHistory(state)
	};
}

/**
 * Dev only: adds a finished upload to the mock's files, as the server does
 * at the end of a tus upload (a used name gets "name (2).ext"). The upload
 * queue calls it under `npm run dev:mock`. Acts as the signed-in person, so
 * a space that is not theirs is a 404, and a full quota a 413.
 */
export async function mockAddFile(
	target: { spaceId: number; parentId: string | null },
	file: { name: string; size: number; type: string; replaceId?: string },
	options: Pick<MockOptions, 'storage' | 'now'> = {}
): Promise<FileNode> {
	const storage = options.storage ?? defaultBacking();
	const state = readState(storage);
	const user = state.users.find((u) => u.id === state.sessionUserId && !u.disabled);
	if (!user) throw new ApiError(401, 'unauthenticated', 'Sign in first');
	const mount = mnt.mountById(state.mounts, target.spaceId);
	if (mount) {
		const access = mnt.accessOf(mount, user);
		if (access === null) throw new ApiError(404, 'not_found', 'No such space');
		const refusal = mnt.writeRefusal(mount);
		if (refusal) throw refusal;
		const iso = new Date((options.now ?? Date.now)()).toISOString();
		const node = tree.addFile(state.files, mount.id, target.parentId, file, iso);
		storage.setItem(STATE_KEY, JSON.stringify(state));
		return tree.toFileNode(state.files, node);
	}
	if (state.mode === 'mounted' || target.spaceId !== user.id) {
		throw new ApiError(404, 'not_found', 'No such space');
	}
	const space = spaceOf(state, user);
	const iso = new Date((options.now ?? Date.now)()).toISOString();
	// With the history, "Replace" gives the named file its new content, whose
	// old size counts in no quota (as the server does).
	const replaced = file.replaceId
		? state.files.nodes.find((n) => n.id === file.replaceId)
		: undefined;
	const credit =
		space.history && replaced?.spaceId === user.id && !replaced.isDir ? replaced.size : 0;
	if (
		space.quotaBytes !== null &&
		Math.max((space.usedBytes ?? 0) - credit, 0) + file.size > space.quotaBytes
	) {
		throw new ApiError(413, 'quota_exceeded', 'Not enough space left');
	}
	if (space.history && file.replaceId) {
		const node = tree.replaceFile(
			state.files,
			user.id,
			target.parentId,
			file.replaceId,
			file,
			iso
		);
		if (node) {
			storage.setItem(STATE_KEY, JSON.stringify(state));
			return tree.toFileNode(state.files, node);
		}
	}
	const node = tree.addFile(state.files, user.id, target.parentId, file, iso);
	storage.setItem(STATE_KEY, JSON.stringify(state));
	return tree.toFileNode(state.files, node);
}

/** The S3 field errors (an endpoint that is not a URL is not refused: the test finds it unreachable), keyed `s3.<field>` like POST /setup/test-storage (`storage.` is added for setup). */
function s3Fields(s3: S3Config | undefined): FieldErrors {
	const fields: FieldErrors = {};
	for (const key of ['endpoint', 'bucket', 'accessKey', 'secretKey'] as const) {
		if (!s3?.[key]?.trim()) fields[`s3.${key}`] = 'required';
	}
	if (s3?.endpoint?.trim() && store.endpointInvalid(s3.endpoint))
		fields['s3.endpoint'] = 'invalid';
	if (s3?.bucket?.trim() && !isBucketName(s3.bucket.trim())) fields['s3.bucket'] = 'invalid';
	return fields;
}

function validation(fields: FieldErrors): ApiError {
	return new ApiError(422, 'validation', 'Some fields are invalid', { fields });
}

export function createMockApi(options: MockOptions = {}): Api {
	const latencyMs = options.latencyMs ?? MOCK_LATENCY_MS;
	const now = options.now ?? (() => Date.now());

	function backing(): Pick<Storage, 'getItem' | 'setItem'> {
		return options.storage ?? defaultBacking();
	}

	function read(): State {
		const state = readState(backing());
		mnt.settle(state.mounts, now());
		return state;
	}

	function write(state: State): void {
		backing().setItem(STATE_KEY, JSON.stringify(state));
	}

	// Dev only (`?mock=ready` or `?mock=login`): runs setup once so a screen
	// can be opened directly, signed in or not. Does nothing if setup is done.
	let prepared = false;
	async function prepare(): Promise<void> {
		if (!options.preset || prepared) return;
		prepared = true;
		if (read().done) return;
		const onS3 =
			options.demoStorage === 's3' ||
			options.demoStorage === 's3-locked' ||
			options.demoStorage === 's3-down';
		await api.setup(MOCK_SETUP_CODE, {
			admin: { username: 'alex', password: 'Tr0ub4dor&3xyz' },
			audience: 'personal',
			storage: {
				mode: 'managed',
				backend: onS3 ? 's3' : 'local',
				...(onS3
					? {
							s3: {
								endpoint: 'https://s3.example.org',
								region: 'eu-west-3',
								bucket: 'orrby-files',
								prefix: 'orrby/',
								accessKey: 'AKIA-DEMO',
								secretKey: 'demo-secret',
								pathStyle: false
							}
						}
					: {}),
				mounts: []
			}
		});
		if (options.demoStorage === 's3-locked' || options.demoStorage === 's3-down') {
			const state = read();
			if (options.demoStorage === 's3-locked') state.storage.locked = 'missing';
			else state.storage.down = true;
			write(state);
		}
		if (options.demoMounts) demoMounts();
		if (options.demoAddons || options.demoEntra) {
			const state = read();
			const addons =
				options.demoAddons ??
				(options.demoEntra === 'onedirectory' ? 'directory' : 'entra');
			state.v02 = v02.emptyV02(now(), addons);
			if (addons === 'directory') seedDirectoryUsers(state, now());
			if (addons === 'entra' && options.demoEntra) seedEntra(state, options.demoEntra, now());
			// `&addons=all`: Entra ID is added there too, with its settings saved.
			if (addons === 'all') seedEntra(state, options.demoEntra ?? 'ready', now());
			write(state);
		}
		if (options.demoAccess) {
			// Notes for the groups RH and Direction of mock-teams/groups.ts only.
			const state = read();
			v02State(state).access = { notes: { users: [], groups: [1, 3] } };
			write(state);
		}
		if (options.demoCleanup) {
			const state = read();
			const admin = state.users.find((u) => u.isAdmin);
			if (admin && state.mode !== 'mounted') {
				v02b.seedCleanupDemo(
					state.files,
					v02bState(state),
					spaceOf(state, admin).id,
					now()
				);
				write(state);
			}
		}
		if (options.preset === 'login') await api.logout();
	}

	/** Mounted spaces in every state, for the screens and the screenshots (`&mounts=demo`). */
	function demoMounts(): void {
		const state = read();
		const time = now();
		const everyone = state.users.filter((u) => !u.isAdmin);
		const [camille, sami] = everyone;
		mnt.addMock(
			state.mounts,
			state.files,
			{
				path: '/mnt/photos',
				name: 'Photos',
				readOnly: false,
				showHidden: false,
				access: [
					{ userId: camille.id, level: 'write' },
					{ userId: sami.id, level: 'read' }
				]
			},
			time - 3 * 3600_000,
			{ totalFiles: 18432, scanMs: 600 }
		);
		mnt.addMock(
			state.mounts,
			state.files,
			{ path: '/mnt/media', name: 'Médias', readOnly: true, showHidden: false, access: [] },
			time - 90_000,
			{ totalFiles: 52000, scanMs: 600_000 }
		);
		const documents = mnt.addMock(
			state.mounts,
			state.files,
			{
				path: '/mnt/documents',
				name: 'Documents',
				readOnly: false,
				showHidden: true,
				access: []
			},
			time - 5 * 3600_000,
			{ totalFiles: 3100, scanMs: 600 }
		);
		documents.files = documents.totalFiles;
		documents.state = 'offline';
		documents.problem = 'missing';
		documents.watch = 'unsupported';
		const archive = mnt.addMock(
			state.mounts,
			state.files,
			{
				path: '/mnt/archive-usb',
				name: 'Archive USB',
				readOnly: true,
				showHidden: false,
				access: [{ userId: camille.id, level: 'read' }],
				readOnlyFs: true
			},
			time - 7 * 3600_000,
			{ totalFiles: 240000, scanMs: 600 }
		);
		archive.watch = 'partial';
		write(state);
	}

	async function delay(): Promise<void> {
		await prepare();
		if (latencyMs > 0) await new Promise((resolve) => setTimeout(resolve, latencyMs));
	}

	/** Like the server: setup_done first, then the setup code. */
	function checkSetupCode(state: State, code: string): void {
		if (state.done) throw new ApiError(409, 'setup_done', 'Setup already ran');
		if (normalizeSetupCode(code) !== normalizeSetupCode(MOCK_SETUP_CODE)) {
			throw new ApiError(403, 'setup_code_invalid', 'The setup code is missing or wrong');
		}
	}

	/** `&addons=directory`: people of a directory and of a provider, one gone, one with a temporary password. */
	function seedDirectoryUsers(state: State, time: number): void {
		const day = (n: number) => new Date(time - n * DAY).toISOString();
		const people: [string, Partial<StoredUser>][] = [
			['alexandre', { source: 'ldap', displayName: 'Alexandre', lastLoginAt: day(1) }],
			['noa', { source: 'ldap', displayName: 'Noa', directoryMissingSince: day(41) }],
			['robin', { source: 'oidc', displayName: 'Robin', lastLoginAt: day(2) }],
			['lou', { source: 'ldap', displayName: 'Lou', disabled: true, disabledBy: 'directory' }]
		];
		for (const [username, fields] of people) {
			newUser(state, {
				username,
				password: '',
				usedBytes: 3 * GB,
				createdAt: day(20),
				...fields
			});
		}
	}

	/** `&mockEntra=`: the saved settings and secret, the accounts of the sync, the signed-in person from Entra ID. */
	function seedEntra(state: State, demo: EntraDemo, time: number): void {
		const day = (n: number) => new Date(time - n * DAY).toISOString();
		const v02s = v02State(state);
		v02s.settings = { ...v02s.settings, entra: entraDemoSettings(demo) };
		v02s.entraSecretSet = demo !== 'empty';
		if (demo === 'empty') return;
		const entra = { source: 'ldap', directoryKind: 'entra' } as const;
		const people: [string, Partial<StoredUser>][] = [
			['camille', { ...entra, displayName: 'Camille', lastLoginAt: day(1) }],
			['yanis', { ...entra, displayName: 'Yanis', lastLoginAt: day(3) }],
			['noa', { ...entra, displayName: 'Noa', directoryMissingSince: day(12) }],
			['lou', { ...entra, displayName: 'Lou', disabled: true, disabledBy: 'directory' }],
			['robin', { source: 'oidc', displayName: 'Robin', lastLoginAt: day(2) }],
			['emma', { source: 'ldap', directoryKind: 'ldap', displayName: 'Emma' }]
		];
		for (const [username, fields] of people) {
			newUser(state, {
				username,
				password: '',
				usedBytes: 3 * GB,
				createdAt: day(20),
				...fields
			});
		}
		// The signed-in administrator comes from Entra ID too (the account card says it).
		const me = state.users.find((u) => u.id === state.sessionUserId);
		if (me) Object.assign(me, entra);
	}

	function sessionUser(state: State): StoredUser {
		const user = state.users.find((u) => u.id === state.sessionUserId && !u.disabled);
		if (!user) throw new ApiError(401, 'unauthenticated', 'Sign in first');
		return user;
	}

	function adminUser(state: State): StoredUser {
		const user = sessionUser(state);
		if (!user.isAdmin) throw new ApiError(403, 'forbidden', 'Administrators only');
		return user;
	}

	/**
	 * The state for a call about the storage move: the demo's move is put the
	 * first time, and a move started from the page follows the clock.
	 */
	let moveSeeded = false;
	let cryptSeeded = false;
	function readMove(): State {
		const state = read();
		adminUser(state);
		let changed = false;
		if (!moveSeeded && options.demoMove) {
			moveSeeded = true;
			store.seedMove(state.storage, options.demoMove, now());
			changed = true;
		}
		if (!cryptSeeded && options.demoCrypt) {
			cryptSeeded = true;
			state.storage.crypt = crypt.seedCrypt(now(), options.demoCrypt);
			if (crypt.demoKeepsOldS3(options.demoCrypt) && state.storage.backend === 's3') {
				store.seedOldS3(state.storage, now(), options.demoCrypt === 'old_encrypted');
			}
			changed = true;
		}
		changed = crypt.advanceCrypt(state.storage.crypt, now()) || changed;
		changed = store.advanceMove(state.storage, now()) || changed;
		changed = store.advanceErase(state.storage, now()) || changed;
		if (changed) write(state);
		return state;
	}

	function moveRefused(state: State, request: StorageMoveTarget): StorageMoveCheck {
		const fields: FieldErrors = {};
		const target = request.target;
		if (target.backend === 's3') {
			for (const [key, code] of Object.entries(s3Fields(target.s3))) {
				fields[`target.${key}`] = code;
			}
			if (!(target.s3?.prefix ?? '').replace(/^\/+|\/+$/g, '').trim()) {
				fields['target.s3.prefix'] = 'required';
			}
		} else if (target.backend !== 'local') fields['target.backend'] = 'invalid';
		if (Object.keys(fields).length > 0) throw validation(fields);
		return store.moveCheck(state.storage, request, now());
	}

	/** The encryption of the state, made on first use. */
	function cryptOf(state: State): crypt.MockCrypt {
		return (state.storage.crypt ??= crypt.emptyCrypt());
	}

	/** An action on the encryption: it answers `{ encryption }`, or with the recovery file for `key`. */
	function cryptAct<T = void>(
		run: (state: State) => T
	): T extends void ? { encryption: FilesEncryption } : T {
		const state = readMove();
		const result = run(state);
		write(state);
		return (
			result === undefined
				? { encryption: crypt.encryptionOf(state.storage.backend, state.storage.crypt) }
				: result
		) as never;
	}

	/** An action on the move: refused with 409 `move_bad_state` when the move is not in the right state. */
	function moveAct(action: Parameters<typeof store.moveAction>[1]): { move: StorageMove } {
		const state = readMove();
		if (!store.moveAction(state.storage, action, now()) || !state.storage.moving?.move) {
			throw new ApiError(409, 'move_bad_state', 'The move is not in that state');
		}
		write(state);
		return { move: state.storage.moving.move };
	}

	function newUser(
		state: State,
		fields: Partial<StoredUser> & { username: string; password: string }
	) {
		const iso = new Date(now()).toISOString();
		const user: StoredUser = {
			id: state.nextId++,
			isAdmin: false,
			source: 'local',
			disabled: false,
			quotaBytes: null,
			usedBytes: 0,
			createdAt: iso,
			lastLoginAt: null,
			...fields
		};
		// Existing folders only: no personal space, so nothing is used.
		if (state.mode === 'mounted') user.usedBytes = 0;
		state.users.push(user);
		return user;
	}

	function validateStorage(request: SetupRequest, fields: FieldErrors): void {
		const { mode, backend, s3, mounts } = request.storage ?? {};
		if (mode !== 'managed' && mode !== 'mounted' && mode !== 'both') {
			fields['storage.mode'] = 'invalid';
			return;
		}
		if (mode !== 'mounted' && backend !== 'local' && backend !== 's3') {
			fields['storage.backend'] = 'invalid';
		}
		if (mode !== 'mounted' && backend === 's3') {
			for (const [field, code] of Object.entries(s3Fields(s3))) {
				fields[`storage.${field}`] = code;
			}
		}
		if (mode === 'managed') {
			if (mounts?.length) fields['storage.mounts'] = 'invalid';
		} else if (!mounts?.length) {
			fields['storage.mounts'] = 'required';
		} else if (
			mounts.some((choice) => MOCK_MOUNTS.some((m) => m.path === choice.path && m.problem))
		) {
			fields['storage.mounts'] = 'invalid';
		}
	}

	/** The administration view of the storage: the mounted spaces and the folders found under /mnt. */
	function withMounts(state: State, storage: AdminStorage): AdminStorage {
		return {
			...storage,
			mode: state.mode,
			mounts: state.mounts.list.map(mnt.adminMount),
			availableMounts: mnt.availableFolders(state.mounts, MOCK_MOUNTS)
		};
	}

	/**
	 * The space a route works in. With `spaceId` that one (a mounted space the
	 * caller has no access to, or any other person's space, is a 404 like one
	 * that does not exist); with `nodeId` the space of that node; with neither
	 * the caller's personal space. `write` refuses what a write would be
	 * refused: 503 `space_offline` for a missing folder, 403 for a read-only
	 * space.
	 */
	function ownSpace(
		spaceId?: number,
		write = false,
		nodeId?: string
	): { state: State; space: Space } {
		const state = read();
		const me = sessionUser(state);
		const nodeSpace = nodeId
			? state.files.nodes.find((node) => node.id === nodeId)?.spaceId
			: undefined;
		const mount = mnt.mountById(state.mounts, spaceId ?? nodeSpace ?? -1);
		if (mount) {
			const access = mnt.accessOf(mount, me);
			if (access === null) throw new ApiError(404, 'not_found', 'No such space');
			if (write) {
				const refusal = mnt.writeRefusal(mount);
				if (refusal) throw refusal;
			}
			return { state, space: mnt.spaceOf(mount, state.files, access) };
		}
		if (state.mode === 'mounted' || (spaceId !== undefined && spaceId !== me.id)) {
			throw new ApiError(404, 'not_found', 'No such space');
		}
		if (store.storageUnavailable(state.storage)) {
			throw new ApiError(503, 'storage_unavailable', 'The storage is unavailable');
		}
		return { state, space: spaceOf(state, me) };
	}

	function children(state: State, space: Space, folderId: string | null) {
		const { folder, path } = tree.folderListing(state.files, space.id, folderId);
		const who = caller(state);
		return {
			space,
			folder,
			path,
			access: space.access,
			children: tree
				.sortedChildren(state.files, space.id, folderId)
				.map((node) => v02.decorate(who, node))
				// A link the caller made still works: the `shared` mark (types.ts).
				.map((node) =>
					links.isShared(who.userId, node.id) ? { ...node, shared: true } : node
				)
		};
	}

	/** Share and drop links (mock-links.ts), in memory: a reload starts from the demo. */
	const links = new MockLinks(now);
	// The mock's download links lead nowhere: a click on one of a link's file
	// counts as a download, so `demo-file` (2 at most) runs out at the third.
	globalThis.document?.addEventListener('click', (event) => {
		const href = (event.target as Element | null)
			?.closest?.('a[download]')
			?.getAttribute('href');
		const prefix = '#mock-public-download-';
		if (!href?.startsWith(prefix)) return;
		try {
			links.download(href.slice(prefix.length));
		} catch {
			// An unknown token or a link that is over: nothing more to count.
		}
	});

	/** The signed-in person, as the link routes see them. */
	function linkCaller(state: State): LinkCaller {
		const me = sessionUser(state);
		const { spaces } = caller(state);
		return {
			userId: me.id,
			username: me.username,
			isAdmin: me.isAdmin,
			canCreateLinks: toUser(me, state).linkPermission?.effective === true,
			item(nodeId) {
				const node = state.files.nodes.find((n) => n.id === nodeId);
				const space = node && spaces.find((s) => s.id === node.spaceId);
				if (!node || !space) return null;
				return {
					id: node.id,
					spaceId: node.spaceId,
					parentId: node.parentId,
					name: node.name,
					isDir: node.isDir,
					size: node.size,
					mime: node.mime,
					write: space.access === 'write' || space.access === 'full',
					trashed: node.trashedAt !== null
				};
			}
		};
	}

	/** The signed-in person, as the v0.2 routes see them (mock-v02.ts). */
	function caller(state: State): v02.Caller {
		const me = sessionUser(state);
		state.v02 ??= v02.emptyV02(now());
		const own = state.mode === 'mounted' ? [] : [spaceOf(state, me)];
		const mounted = state.mounts.list.flatMap((mount) => {
			const access = mnt.accessOf(mount, me);
			return access === null ? [] : [mnt.spaceOf(mount, state.files, access)];
		});
		return {
			userId: me.id,
			isAdmin: me.isAdmin,
			spaces: [...own, ...mounted],
			files: state.files,
			v02: state.v02,
			now: now(),
			notesOwnerId: (state.users.find((u) => u.isAdmin) ?? me).id
		};
	}

	/** The v0.2 state as stored, the demo when it never was. */
	function v02State(state: State): v02.V02State {
		state.v02 ??= v02.emptyV02(now());
		return state.v02;
	}

	/** Who the access rules can name (1.7.0): the accounts, and the groups of mock-teams with their members. */
	async function accessDirectory(state: State): Promise<v02.AccessDirectory> {
		const { groups } = await api.teams.groups.listGroups();
		const details = await Promise.all(groups.map((g) => api.teams.groups.getGroup(g.id)));
		return {
			users: state.users.map((u) => ({ id: u.id, name: u.username, disabled: u.disabled })),
			groups: details.map((g) => ({
				id: g.id,
				name: g.name,
				source: g.source,
				memberIds: g.members.map((member) => member.id)
			}))
		};
	}

	/** The second-wave state as stored, empty when it never was. */
	/**
	 * The history of the space that holds `nodeId` (or `spaceId`): 409
	 * `history_unavailable` for a mounted space, 404 as the files routes.
	 */
	function historyOf(spaceId?: number, nodeId?: string) {
		const { state, space } = ownSpace(spaceId, false, nodeId);
		// 404 before 409: a node the caller cannot reach is not told apart.
		if (nodeId !== undefined && !state.files.nodes.some((n) => n.id === nodeId)) {
			const known = state.history?.rows.some(
				(r) => r.nodeId === nodeId && r.spaceId === space.id
			);
			if (!known) throw new ApiError(404, 'not_found', 'No such file or folder');
		}
		if (space.kind === 'mounted') {
			throw new ApiError(409, 'history_unavailable', 'This space has no history');
		}
		return {
			state,
			history: (state.history ??= hist.emptyHistory()),
			ctx: historyCtx(state, space.id)
		};
	}

	/** The history context of a managed space, as the signed-in person sees it. */
	function historyCtx(state: State, spaceId: number, userId?: number): hist.HistoryContext {
		const me = sessionUser(state);
		return {
			files: state.files,
			spaceId,
			userId: userId ?? me.id,
			username: (id) => state.users.find((u) => u.id === id)?.username,
			nowMs: now(),
			hidden: options.historyHidden ?? new Set(),
			quotaBytes: state.users.find((u) => u.id === spaceId)?.quotaBytes ?? null
		};
	}

	function v02bState(state: State): v02b.V02bState {
		state.v02b ??= v02b.emptyV02b();
		return state.v02b;
	}

	const backup = mockServerBackup({
		delay,
		now,
		demo: options.demoBackup,
		restoreDemo: options.demoRestore,
		baseUrlFromEnv: options.demoAddress === 'env',
		checkSetupCode: (code) => checkSetupCode(read(), code),
		requireAdmin: () => void adminUser(read()),
		serverZone: () => ({
			value: read().timeZone ?? zone.initialZone(options.demoZone),
			machine: zone.mockMachine(options.demoZone)
		})
	});

	const api: Api = {
		async setupStatus() {
			await delay();
			return { done: read().done || backup.restored() };
		},

		async verifySetupCode(code: string) {
			await delay();
			checkSetupCode(read(), code);
		},

		async setupMounts(code: string) {
			await delay();
			checkSetupCode(read(), code);
			return { mounts: MOCK_MOUNTS };
		},

		async testStorage(code: string, request: TestStorageRequest) {
			await delay();
			checkSetupCode(read(), code);
			const fields = s3Fields(request.s3);
			if (Object.keys(fields).length > 0) throw validation(fields);
			return store.testS3(request.s3);
		},

		async setupCheckup(code: string, request: SetupCheckupRequest) {
			await delay();
			checkSetupCode(read(), code);
			if (request.backend === 's3') {
				const fields = s3Fields(request.s3);
				if (Object.keys(fields).length > 0) throw validation(fields);
			}
			const report = store.setupReport(
				request.backend,
				request.backend === 's3' ? request.s3 : undefined,
				new Date(now()).toISOString()
			);
			if (!request.mounts?.length) return report;
			return {
				...report,
				findings: [
					...mnt.setupMountFindings(request.mounts, MOCK_MOUNTS),
					...report.findings
				]
			};
		},

		async adminCheckup() {
			await delay();
			const state = read();
			adminUser(state);
			const report = store.adminReport(state.storage, new Date(now()).toISOString());
			return {
				...report,
				findings: [...report.findings, ...state.mounts.list.flatMap(mnt.mountFindings)]
			};
		},

		async adminAbout() {
			await delay();
			const state = read();
			adminUser(state);
			state.updates ??= {};
			const updates = upd.mockAboutUpdates(state.updates, options.demoUpdate);
			write(state);
			return { version: updates.current, dataDir: '/data', schemaVersion: 14, updates };
		},

		async adminSettings() {
			await delay();
			const state = read();
			adminUser(state);
			return {
				homeDiskForQuotaUsers: state.homeDiskForQuotaUsers === true,
				linkCreation: state.linkCreation ?? 'everyone',
				updateCheck: upd.updateCheckOn(state.updates, options.demoUpdate),
				personalExport: state.personalExport !== false,
				...addressFields(state, options.demoAddress),
				...zone.zoneFields(state.timeZone, options.demoZone, state.timeZoneChosen)
			};
		},

		async setBaseUrl(request) {
			await delay();
			const state = read();
			adminUser(state);
			if (typeof request.baseUrl !== 'string' || addressInvalid(request.baseUrl)) {
				throw validation({ baseUrl: 'invalid' });
			}
			if (options.demoAddress === 'env') {
				throw new ApiError(409, 'base_url_from_env', 'ORRBY_BASE_URL is set');
			}
			state.baseUrlSaved = normalizeAddress(request.baseUrl);
			write(state);
			return addressFields(state, options.demoAddress);
		},

		async updateAdminSettings(request) {
			await delay();
			const state = read();
			adminUser(state);
			const fields: FieldErrors = {};
			for (const [key, value] of Object.entries(request as Record<string, unknown>)) {
				if (key === 'linkCreation') {
					if (value !== 'everyone' && value !== 'allowed_only') fields[key] = 'invalid';
				} else if (key === 'timeZone') {
					if (!zone.checkZone(value)) fields[key] = 'invalid';
				} else if (
					(key !== 'homeDiskForQuotaUsers' &&
						key !== 'updateCheck' &&
						key !== 'personalExport') ||
					typeof value !== 'boolean'
				) {
					fields[key] = 'invalid';
				}
			}
			if (Object.keys(fields).length > 0) throw validation(fields);
			if (request.homeDiskForQuotaUsers !== undefined) {
				state.homeDiskForQuotaUsers = request.homeDiskForQuotaUsers;
			}
			if (request.linkCreation !== undefined) state.linkCreation = request.linkCreation;
			if (request.personalExport !== undefined) state.personalExport = request.personalExport;
			if (request.timeZone !== undefined) {
				state.timeZone = request.timeZone;
				state.timeZoneChosen = true;
			}
			if (request.updateCheck !== undefined) {
				state.updates ??= {};
				upd.setUpdateCheck(state.updates, options.demoUpdate, request.updateCheck);
			}
			write(state);
			return {
				homeDiskForQuotaUsers: state.homeDiskForQuotaUsers === true,
				linkCreation: state.linkCreation ?? 'everyone',
				updateCheck: upd.updateCheckOn(state.updates, options.demoUpdate),
				personalExport: state.personalExport !== false,
				...addressFields(state, options.demoAddress),
				...zone.zoneFields(state.timeZone, options.demoZone, state.timeZoneChosen)
			};
		},

		async adminStorage() {
			await delay();
			const state = readMove();
			return withMounts(state, store.adminStorage(state.storage));
		},

		async saveS3Keys(request: S3KeysRequest) {
			await delay();
			const state = read();
			adminUser(state);
			if (state.storage.backend !== 's3') {
				throw new ApiError(409, 'backend_locked', 'This storage is not S3');
			}
			if (state.storage.locked)
				throw new ApiError(409, 'vault_locked', 'The vault is locked');
			const fields: FieldErrors = {};
			if (!request.accessKey?.trim()) fields.accessKey = 'required';
			if (!request.secretKey?.trim()) fields.secretKey = 'required';
			if (Object.keys(fields).length > 0) throw validation(fields);
			const { saved, findings } = store.applyKeys(
				state.storage,
				{ accessKey: request.accessKey.trim(), secretKey: request.secretKey },
				new Date(now()).toISOString()
			);
			if (saved) write(state);
			return {
				saved,
				findings,
				storage: withMounts(state, store.adminStorage(state.storage))
			};
		},

		async resetVault(request: VaultResetRequest) {
			await delay();
			const state = read();
			adminUser(state);
			if (request.confirm !== true)
				throw new ApiError(400, 'bad_request', 'Confirm the reset');
			if (state.storage.locked === '') {
				throw new ApiError(409, 'vault_not_locked', 'The vault is not locked');
			}
			if (request.fingerprint !== store.fingerprintOf(state.storage.secrets)) {
				throw new ApiError(409, 'vault_changed', 'The vault has changed');
			}
			crypt.checkRecoveryForReset(state.storage.crypt, request.recoveryKey);
			store.resetVault(state.storage);
			write(state);
			return withMounts(state, store.adminStorage(state.storage));
		},

		async storageMove() {
			await delay();
			const state = readMove();
			return {
				move: state.storage.moving?.move ?? null,
				old: state.storage.moving?.old ?? null
			};
		},

		async checkStorageMove(request: StorageMoveTarget) {
			await delay();
			return moveRefused(readMove(), request);
		},

		async startStorageMove(request: StorageMoveStart) {
			await delay();
			const state = readMove();
			const open = state.storage.moving?.move;
			if (open && !['cancelled', 'old_deleted', 'old_forgotten'].includes(open.state)) {
				throw new ApiError(409, 'storage_move_running', 'A move is already running');
			}
			const check = moveRefused(state, request);
			if (check.refusal) {
				throw new ApiError(422, 'move_refused', 'This move is refused', {
					details: { refusal: check.refusal }
				});
			}
			if (check.historyCap && request.acceptHistoryCap !== true) {
				throw new ApiError(409, 'move_history_cap', 'The cap of old versions changes');
			}
			const move = store.startMove(state.storage, request, now());
			write(state);
			return { move };
		},

		async pauseStorageMove() {
			await delay();
			return moveAct('pause');
		},

		async resumeStorageMove() {
			await delay();
			return moveAct('resume');
		},

		async retryStorageMove() {
			await delay();
			return moveAct('retry');
		},

		async cancelStorageMove() {
			await delay();
			return moveAct('cancel');
		},

		async approveStorageMove(problems: number) {
			await delay();
			const seen = readMove().storage.moving?.move?.problems;
			if (seen !== undefined && seen !== problems) {
				throw new ApiError(409, 'move_problems_changed', 'The list of problems changed');
			}
			return moveAct('approve');
		},

		async storageMoveProblems(cursor?: string) {
			await delay();
			const moving = readMove().storage.moving;
			if (!moving?.move) throw new ApiError(404, 'not_found', 'No storage move');
			const from = cursor ? Number(cursor) : 0;
			const page = moving.problems.slice(from, from + 100);
			return {
				problems: page,
				...(from + 100 < moving.problems.length ? { next: String(from + 100) } : {})
			};
		},

		async filesCryptCheck() {
			await delay();
			const state = readMove();
			return crypt.checkCrypt(state.storage.backend, state.storage.crypt);
		},

		async filesCryptKey() {
			await delay();
			return cryptAct((state) => crypt.giveKey(state.storage.backend, cryptOf(state), now()));
		},

		async filesCryptStart(request: FilesEncryptionStart) {
			await delay();
			return cryptAct((state) =>
				crypt.startCrypt(state.storage.backend, cryptOf(state), request, now())
			);
		},

		async filesCryptDisable() {
			await delay();
			return cryptAct((state) =>
				crypt.disableCrypt(state.storage.backend, cryptOf(state), now())
			);
		},

		async filesCryptPause() {
			await delay();
			return cryptAct((state) => crypt.pauseCrypt(cryptOf(state), now()));
		},

		async filesCryptResume() {
			await delay();
			return cryptAct((state) => crypt.resumeCrypt(cryptOf(state), now()));
		},

		async filesCryptRetry() {
			await delay();
			return cryptAct((state) => crypt.retryCrypt(cryptOf(state), now()));
		},

		async filesCryptApprove(problems: number) {
			await delay();
			return cryptAct((state) => crypt.approveCrypt(cryptOf(state), problems, now()));
		},

		async filesCryptProblems(cursor?: string) {
			await delay();
			const state = readMove();
			return crypt.cryptProblems(cryptOf(state), cursor);
		},

		async eraseOldStorage() {
			await delay();
			return moveAct('erase');
		},

		async forgetOldStorage() {
			await delay();
			const { move } = moveAct('forget');
			return { move, old: null };
		},

		async remindOldStorageLater() {
			await delay();
			const state = readMove();
			const old = state.storage.moving?.old;
			if (!old) throw new ApiError(409, 'move_bad_state', 'There is no old storage');
			old.remind = false;
			old.keptSince = new Date(now()).toISOString();
			write(state);
			return { old };
		},

		async addMount(request: AddMountRequest) {
			await delay();
			const state = read();
			adminUser(state);
			const fields = mnt.checkAdd(state.mounts, MOCK_MOUNTS, state.users, request);
			if (Object.keys(fields).length > 0) throw mnt.validation(fields);
			const folder = MOCK_MOUNTS.find((item) => item.path === request.path.trim());
			const mount = mnt.addMock(
				state.mounts,
				state.files,
				{ ...request, readOnlyFs: folder?.readOnlyFs ?? false },
				now()
			);
			write(state);
			return { mount: mnt.adminMount(mount) };
		},

		async updateMount(id: number, request: UpdateMountRequest) {
			await delay();
			const state = read();
			adminUser(state);
			const mount = mnt.mountById(state.mounts, id);
			if (!mount) throw new ApiError(404, 'not_found', 'No such mounted space');
			const fields = mnt.checkUpdate(state.mounts, id, state.users, request);
			if (Object.keys(fields).length > 0) throw mnt.validation(fields);
			mnt.updateMock(mount, request);
			write(state);
			return { mount: mnt.adminMount(mount) };
		},

		async removeMount(id: number, request: RemoveMountRequest) {
			await delay();
			const state = read();
			adminUser(state);
			const mount = mnt.mountById(state.mounts, id);
			if (!mount) throw new ApiError(404, 'not_found', 'No such mounted space');
			if (request.confirm !== mount.name) {
				throw new ApiError(409, 'mount_confirm', 'Type the name of the space to remove it');
			}
			mnt.removeMock(state.mounts, state.files, id);
			write(state);
		},

		async rescanMount(id: number, request: RescanMountRequest) {
			await delay();
			const state = read();
			adminUser(state);
			const mount = mnt.mountById(state.mounts, id);
			if (!mount) throw new ApiError(404, 'not_found', 'No such mounted space');
			mnt.rescanMock(mount, now(), request.confirmEmpty === true);
			write(state);
			return { mount: mnt.adminMount(mount) };
		},

		async setup(code: string, request: SetupRequest) {
			await delay();
			const state = read();
			checkSetupCode(state, code);

			const fields: FieldErrors = {};
			const usernameError = validateUsername(request.admin?.username ?? '');
			if (usernameError) fields['admin.username'] = usernameError;
			const passwordError = mockAccountPassword(
				accountRule(),
				request.admin?.password ?? '',
				request.admin?.username ?? ''
			);
			if (passwordError) fields['admin.password'] = passwordError;
			if (!request.audience) fields['audience'] = 'required';
			else if (request.audience !== 'personal' && request.audience !== 'team') {
				fields['audience'] = 'invalid';
			}
			validateStorage(request, fields);
			if (Object.keys(fields).length > 0) throw validation(fields);
			// S3 is tested again by the server: a failing test creates nothing.
			if (request.storage.mode !== 'mounted' && request.storage.backend === 's3') {
				const test = store.testS3(request.storage.s3!);
				if (!test.ok) {
					throw new ApiError(422, 'storage_test_failed', 'The S3 test failed', {
						findings: test.findings
					});
				}
			}

			state.mode = request.storage.mode;
			const time = now();
			state.storage = store.storageFromSetup(
				request.storage.mode === 'mounted' ? 'local' : request.storage.backend,
				request.storage.s3,
				new Date(time).toISOString()
			);
			if (request.storage.encrypt && state.storage.backend === 's3') {
				state.storage.crypt = crypt.preparedCrypt();
			}
			const admin = newUser(state, {
				username: request.admin.username,
				password: request.admin.password,
				isAdmin: true,
				usedBytes: 12.4 * GB,
				lastLoginAt: new Date(time).toISOString()
			});
			newUser(state, {
				username: 'camille',
				password: MOCK_DEMO_PASSWORD,
				usedBytes: 38.2 * GB,
				quotaBytes: 100 * GB,
				// Forbidden: the Users page shows a person without the permission.
				linkPermission: { setting: 'forbidden', effective: false, source: 'own' },
				createdAt: new Date(time - 40 * DAY).toISOString(),
				lastLoginAt: new Date(time - 2 * DAY).toISOString()
			});
			newUser(state, {
				username: 'sami',
				password: MOCK_DEMO_PASSWORD,
				usedBytes: 47.5 * GB,
				quotaBytes: 50 * GB,
				createdAt: new Date(time - 12 * DAY).toISOString(),
				lastLoginAt: new Date(time - 3 * 60 * 60 * 1000).toISOString()
			});
			tree.seedDemo(state.files, admin.id, time);
			if (request.storage.mode !== 'managed') {
				for (const choice of request.storage.mounts) {
					const folder = MOCK_MOUNTS.find((item) => item.path === choice.path);
					mnt.addMock(
						state.mounts,
						state.files,
						{
							path: choice.path,
							name: '',
							readOnly: choice.readOnly,
							showHidden: false,
							access: [],
							readOnlyFs: folder?.readOnlyFs ?? false
						},
						time
					);
				}
			}
			state.done = true;
			state.sessionUserId = admin.id;
			write(state);
			return { user: toUser(admin, state) };
		},

		async login(request: LoginRequest) {
			await delay();
			const state = read();
			const time = now();
			const windowEnd = state.windowStart + LOGIN_WINDOW_SECONDS * 1000;
			if (state.failures > 0 && time >= windowEnd) state.failures = 0;
			if (state.failures >= LOGIN_MAX_FAILURES) {
				const wait = Math.max(1, Math.ceil((windowEnd - time) / 1000));
				throw new ApiError(429, 'rate_limited', 'Too many attempts', { retryAfter: wait });
			}
			const user = state.users.find((u) => u.username === request.username.trim());
			if (!user || user.disabled || user.password !== request.password) {
				if (state.failures === 0) state.windowStart = time;
				state.failures++;
				write(state);
				throw new ApiError(401, 'invalid_credentials', 'Wrong username or password');
			}
			state.failures = 0;
			if (user.twoFactor) {
				// The code step: any 6 digits, or a recovery code of the mock.
				write(state);
				mockChallenge = user.id;
				return { twoFactor: { token: 'mock-challenge', expiresIn: 300 } };
			}
			user.lastLoginAt = new Date(time).toISOString();
			state.sessionUserId = user.id;
			write(state);
			return { user: toUser(user, state) };
		},

		async loginCode(request) {
			await delay();
			const state = read();
			const user = state.users.find((u) => u.id === mockChallenge);
			if (!user || request.token !== 'mock-challenge') {
				throw new ApiError(401, 'challenge_expired', 'Sign in again');
			}
			if (!MOCK_CODE.test(request.code.trim()) && !request.code.trim().includes('-')) {
				throw new ApiError(403, 'invalid_code', 'Wrong code', { attemptsLeft: 4 });
			}
			mockChallenge = null;
			user.lastLoginAt = new Date(now()).toISOString();
			state.sessionUserId = user.id;
			write(state);
			return { user: toUser(user, state) };
		},

		async twoFactorStatus() {
			await delay();
			const user = sessionUser(read());
			return user.twoFactor
				? {
						enabled: true,
						available: true,
						enabledAt: new Date(now()).toISOString(),
						recoveryCodesLeft: 10
					}
				: { enabled: false, available: user.source === 'local' };
		},

		async twoFactorSetup(password) {
			await delay();
			const user = sessionUser(read());
			if (password !== user.password)
				throw new ApiError(403, 'wrong_password', 'Wrong password');
			if (user.twoFactor) throw new ApiError(409, 'already_enabled', 'Already on');
			const secret = 'JBSWY3DPEHPK3PXPJBSWY3DPEHPK3PXP';
			return {
				secret,
				uri: `otpauth://totp/Orrby:${user.username}?secret=${secret}&issuer=Orrby`,
				qr: MOCK_QR
			};
		},

		async twoFactorEnable(code) {
			await delay();
			const state = read();
			const user = sessionUser(state);
			if (!MOCK_CODE.test(code.trim())) throw new ApiError(403, 'invalid_code', 'Wrong code');
			user.twoFactor = true;
			write(state);
			return { recoveryCodes: mockRecoveryCodes() };
		},

		async twoFactorRecoveryCodes(password, code) {
			await delay();
			const user = sessionUser(read());
			if (password !== user.password)
				throw new ApiError(403, 'wrong_password', 'Wrong password');
			if (!MOCK_CODE.test(code.trim()) && !code.includes('-')) {
				throw new ApiError(403, 'invalid_code', 'Wrong code');
			}
			return { recoveryCodes: mockRecoveryCodes() };
		},

		async twoFactorDisable(password, code) {
			await delay();
			const state = read();
			const user = sessionUser(state);
			if (password !== user.password)
				throw new ApiError(403, 'wrong_password', 'Wrong password');
			if (!MOCK_CODE.test(code.trim()) && !code.includes('-')) {
				throw new ApiError(403, 'invalid_code', 'Wrong code');
			}
			user.twoFactor = false;
			write(state);
		},

		// #329: only the demo of mock-confirm.ts asks a confirmation; these never refuse.
		async confirm() {
			await delay();
		},

		async confirmSso({ return: back }) {
			await delay();
			return { url: back };
		},

		async logout() {
			await delay();
			const state = read();
			state.sessionUserId = null;
			write(state);
		},

		async me() {
			await delay();
			const state = read();
			const user = toUser(sessionUser(state), state);
			return {
				user,
				addons: v02.meAddons(v02State(state)),
				canCreateLinks: user.linkPermission?.effective === true,
				canExport: state.personalExport !== false,
				baseUrl: addressFields(state, options.demoAddress).baseUrl,
				// #329: only the demo (`demoConfirm`) asks a confirmation (mock-confirm.ts).
				confirm: { method: 'password', needsCode: false, until: null },
				// 1.2: only administrators are told (mock-updates.ts).
				update: user.isAdmin
					? upd.mockMeUpdate(state.updates, options.demoUpdate)
					: undefined
			};
		},

		async listUsers() {
			await delay();
			const state = read();
			adminUser(state);
			return { users: state.users.map((u) => toUser(u, state)) };
		},

		async createUser(request: CreateUserRequest) {
			await delay();
			const state = read();
			adminUser(state);
			const fields: FieldErrors = {};
			const usernameError = validateUsername(request.username ?? '');
			if (usernameError) fields.username = usernameError;
			else if (state.users.some((u) => u.username === request.username))
				fields.username = 'taken';
			const passwordError = mockAccountPassword(
				accountRule(),
				request.password ?? '',
				request.username ?? ''
			);
			if (passwordError) fields.password = passwordError;
			if (Object.keys(fields).length > 0) throw validation(fields);
			const user = newUser(state, {
				username: request.username,
				password: request.password,
				isAdmin: Boolean(request.isAdmin)
			});
			write(state);
			return { user: toUser(user, state) };
		},

		async updateUser(id: number, request: UpdateUserRequest) {
			await delay();
			const state = read();
			const me = adminUser(state);
			const user = state.users.find((u) => u.id === id);
			if (!user) throw new ApiError(404, 'not_found', 'No such user');
			const disabling = request.disabled === true && !user.disabled;
			const demoting = request.isAdmin === false && user.isAdmin;
			if (user.id === me.id && (request.disabled === true || request.isAdmin === false)) {
				throw SELF_ACTION();
			}
			if ((disabling || demoting) && leavesNoActiveAdmin(state.users, user)) {
				throw LAST_ADMIN();
			}
			if (request.password !== undefined && user.id === me.id) {
				throw new ApiError(403, 'forbidden', 'Change your own password from Account');
			}
			if (request.password !== undefined) {
				const error = mockAccountPassword(accountRule(), request.password, user.username);
				if (error) throw validation({ password: error });
				user.password = request.password;
			}
			if (request.twoFactor === false) {
				if (user.id === me.id) {
					throw new ApiError(
						409,
						'self_two_factor',
						'Turn off your own from your account'
					);
				}
				user.twoFactor = false;
			}
			if (request.linkPermission !== undefined) {
				const allowed = ['default', 'allowed', 'forbidden'];
				if (!allowed.includes(request.linkPermission)) {
					throw validation({ linkPermission: 'invalid' });
				}
				user.linkPermission = linkPermissionOf(
					user.isAdmin,
					request.linkPermission,
					state.linkCreation ?? 'everyone'
				);
			}
			if (request.disabled !== undefined) user.disabled = request.disabled;
			if (request.isAdmin !== undefined) user.isAdmin = request.isAdmin;
			write(state);
			return { user: toUser(user, state) };
		},

		async deleteUser(id: number) {
			await delay();
			const state = read();
			const me = adminUser(state);
			const target = state.users.find((u) => u.id === id);
			if (!target) throw new ApiError(404, 'not_found', 'No such user');
			if (id === me.id) throw SELF_ACTION();
			if (leavesNoActiveAdmin(state.users, target)) throw LAST_ADMIN();
			state.users = state.users.filter((u) => u.id !== id);
			write(state);
		},

		async home(recent = 8) {
			await delay();
			const state = read();
			const me = sessionUser(state);
			const own = state.mode === 'mounted' ? null : spaceOf(state, me);
			const categories: CategoryUsage[] = FILE_CATEGORIES.map((category) => ({
				category,
				bytes: 0,
				files: 0
			}));
			for (const n of state.files.nodes) {
				if (own === null || n.spaceId !== own.id || n.isDir) continue;
				const category = n.trashedAt ? 'trash' : categoryOfMime(n.mime);
				const row = categories.find((c) => c.category === category)!;
				row.bytes += n.size;
				row.files += 1;
			}
			const mounted = state.mounts.list.flatMap((mount) => {
				const access = mnt.accessOf(mount, me);
				return access === null ? [] : [mnt.spaceOf(mount, state.files, access)];
			});
			const visible = [...(own ? [own] : []), ...mounted];
			const files: RecentFile[] = state.files.nodes
				.filter(
					(n) => !n.isDir && !n.trashedAt && visible.some((sp) => sp.id === n.spaceId)
				)
				.toSorted((a, b) => b.modifiedAt.localeCompare(a.modifiedAt))
				.slice(0, recent)
				.map((n) => {
					const { trashedAt, trashRootId, ...pub } = n;
					void trashedAt;
					void trashRootId;
					const sp = visible.find((v) => v.id === n.spaceId)!;
					return {
						...pub,
						thumbnail: 'none' as const,
						spaceName: sp.name,
						spaceKind: sp.kind,
						path: tree.pathOf(state.files, n)
					};
				});
			return {
				audience: 'personal' as const,
				usage: {
					categories,
					usedBytes: own?.usedBytes ?? 0,
					quotaBytes: own?.quotaBytes ?? null
				},
				// A non-admin account with a quota sees its quota only, unless the admin setting is on.
				disk:
					!me.isAdmin && me.quotaBytes !== null && state.homeDiskForQuotaUsers !== true
						? null
						: { totalBytes: 2 * 1024 ** 4, freeBytes: 1.4 * 1024 ** 4 },
				spaces: mounted.map((sp) => ({
					id: sp.id,
					name: sp.name,
					kind: 'mounted' as const,
					usedBytes: sp.usedBytes
				})),
				recent: files,
				layout: v02b.homeLayout(v02bState(state), me.id, 'personal')
			};
		},

		async listSpaces() {
			await delay();
			const state = read();
			const me = sessionUser(state);
			// Existing folders only: nobody has a personal space.
			const own = state.mode === 'mounted' ? [] : [spaceOf(state, me)];
			const mounted = state.mounts.list.flatMap((mount) => {
				const access = mnt.accessOf(mount, me);
				return access === null ? [] : [mnt.spaceOf(mount, state.files, access)];
			});
			// The team spaces of the mock (mock-teams/groups.ts), live ones, for an
			// administrator, who reaches them all. They have no files in the mock:
			// what lists them (Quotas, the Journal, the pickers) is what reads them here.
			const team: Space[] = me.isAdmin
				? (await api.teams.groups.listTeamSpaces()).spaces
						.filter((s) => s.deletedAt === null)
						.map((s) => ({
							id: s.id,
							kind: 'shared',
							name: s.name,
							readOnly: false,
							access: 'full',
							usedBytes: s.usedBytes,
							quotaBytes: s.quota.bytes,
							quotaState: s.effectiveQuota.state,
							quotaUsedBytes: s.effectiveQuota.usedBytes,
							history: false
						}))
				: [];
			return { spaces: [...own, ...team, ...mounted] };
		},

		async listRoot(spaceId: number) {
			await delay();
			const { state, space } = ownSpace(spaceId);
			return children(state, space, null);
		},

		async getNode(id: string) {
			await delay();
			const { state, space } = ownSpace(undefined, false, id);
			const node = tree.liveNode(state.files, space.id, id);
			return {
				node: tree.toFileNode(state.files, node),
				path: tree.pathOf(state.files, node)
			};
		},

		async listFolder(id: string) {
			await delay();
			const { state, space } = ownSpace(undefined, false, id);
			return children(state, space, id);
		},

		async createFolder(request: CreateFolderRequest) {
			await delay();
			const { state, space } = ownSpace(request.spaceId, true);
			const node = tree.createFolder(
				state.files,
				space.id,
				request.parentId,
				request.name,
				request.onConflict,
				new Date(now()).toISOString()
			);
			write(state);
			return { node: tree.toFileNode(state.files, node) };
		},

		async updateNode(id: string, request: UpdateNodeRequest) {
			await delay();
			const { state, space } = ownSpace(undefined, true, id);
			const node = tree.updateNode(
				state.files,
				space.id,
				id,
				request,
				new Date(now()).toISOString()
			);
			write(state);
			return { node: tree.toFileNode(state.files, node) };
		},

		async copyNodes(request: CopyRequest): Promise<CopyResponse> {
			await delay();
			const { state, space } = ownSpace(request.spaceId, true);
			const plan = tree.planCopy(state.files, { ...request, spaceId: space.id });
			if (tree.copyIsSmall(plan)) {
				const made = tree.applyCopy(state.files, plan, new Date(now()).toISOString());
				write(state);
				return { nodes: made.map((node) => tree.toFileNode(state.files, node)) };
			}
			// A large copy is a task of the queue: the nodes appear when it ends, whole (mock-tasks.ts).
			const target = request.parentId
				? state.files.nodes.find((node) => node.id === request.parentId)
				: undefined;
			const first = plan.sources[0];
			const task = mockTasks.queueCopy(
				{
					id: first.id,
					name: first.name,
					parentId: first.parentId,
					spaceId: first.spaceId
				},
				target
					? {
							id: target.id,
							name: target.name,
							parentId: target.parentId,
							spaceId: target.spaceId
						}
					: null,
				() => {
					const current = read();
					const made = tree.applyCopy(current.files, plan, new Date(now()).toISOString());
					write(current);
					return {
						copied: plan.files,
						bytes: plan.bytes,
						items: made.map((node) => ({ id: node.id, name: node.name })),
						skipped: [],
						more: 0
					};
				}
			);
			return { task };
		},

		async trashNode(id: string) {
			await delay();
			const { state, space } = ownSpace(undefined, true, id);
			tree.trashNode(state.files, space.id, id, new Date(now()).toISOString());
			write(state);
		},

		async listTrash() {
			await delay();
			const state = read();
			const me = sessionUser(state);
			const own =
				state.mode === 'mounted'
					? []
					: tree.listTrash(state.files, me.id, spaceOf(state, me));
			const mounted = state.mounts.list.flatMap((mount) => {
				const access = mnt.accessOf(mount, me);
				return access === null
					? []
					: tree.listTrash(
							state.files,
							mount.id,
							mnt.spaceOf(mount, state.files, access)
						);
			});
			return {
				items: [...own, ...mounted].toSorted((a, b) =>
					b.deletedAt.localeCompare(a.deletedAt)
				)
			};
		},

		async restoreNode(id: string) {
			await delay();
			const { state, space } = ownSpace(undefined, true, id);
			const node = tree.restoreNode(state.files, space.id, id);
			write(state);
			return { node: tree.toFileNode(state.files, node) };
		},

		async deleteForever(id: string) {
			await delay();
			const { state, space } = ownSpace(undefined, true, id);
			tree.deleteForever(state.files, space.id, id);
			write(state);
		},

		async emptyTrash() {
			await delay();
			const state = read();
			const me = sessionUser(state);
			if (state.mode !== 'mounted') {
				tree.emptyTrash(state.files, ownSpace().space.id);
			}
			for (const mount of state.mounts.list) {
				const access = mnt.accessOf(mount, me);
				if (access === 'write' || access === 'full') tree.emptyTrash(state.files, mount.id);
			}
			write(state);
		},

		downloadUrl: (id: string) => `#mock-download-${id}`,
		prepareZip: async (ids: string[]) => {
			const nodes = read().files.nodes.filter((n) => ids.includes(n.id));
			if (nodes.length === 0) throw new ApiError(404, 'not_found', 'Not found.');
			const files = nodes.filter((n) => !n.isDir);
			const date = new Date().toISOString().slice(0, 10);
			return {
				name:
					nodes.length === 1 && nodes[0].isDir
						? `${nodes[0].name}.zip`
						: `Orrby-${date}.zip`,
				files: files.length,
				folders: nodes.length - files.length,
				bytes: files.reduce((sum, n) => sum + (n.size ?? 0), 0),
				token: `mock-${ids.join(',')}`
			};
		},
		zipUrl: (token: string) => `#mock-zip-${token}`,
		thumbnailUrl: (id: string) =>
			mockPreviewUrl(
				read().files.nodes.find((n) => n.id === id),
				'thumbnail'
			),
		contentUrl: (id: string, as?: ContentAs) =>
			mockPreviewUrl(
				read().files.nodes.find((n) => n.id === id),
				as === 'svg' ? 'svg' : 'content'
			),
		// The demo has no file next to a model: the viewer shows it without its textures.
		relatedUrl: (id: string, path: string) => `#mock-related-${id}-${encodeURIComponent(path)}`,

		async adminAddons() {
			await delay();
			const state = read();
			adminUser(state);
			// The demo is kept from its first read: its addedAt, which an erase
			// sends back, does not move with the clock.
			const first = state.v02 === undefined;
			const out = v02.adminAddons(v02State(state), await accessDirectory(state));
			if (first) write(state);
			return out;
		},

		async addonImpact(id: string) {
			await delay();
			const state = read();
			adminUser(state);
			return v02.addonImpact(caller(state), id);
		},

		async addonSettings(id: string) {
			await delay();
			const state = read();
			adminUser(state);
			return v02.addonSettings(v02State(state), id);
		},

		async saveAddonSettings(id: string, settings: Record<string, unknown>) {
			await delay();
			const state = read();
			adminUser(state);
			try {
				return v02.saveAddonSettings(v02State(state), id, settings);
			} finally {
				write(state);
			}
		},

		async applyAddons(request: ApplyAddonsRequest) {
			await delay();
			const state = read();
			adminUser(state);
			const dir = await accessDirectory(state);
			try {
				return v02.applyAddons(v02State(state), request, now(), dir);
			} finally {
				write(state); // a refusal of the demo consumes its flag
			}
		},

		async addonAccess(id) {
			await delay();
			const state = read();
			adminUser(state);
			return v02.addonAccess(v02State(state), id, await accessDirectory(state));
		},

		async saveAddonAccess(id, request) {
			await delay();
			const state = read();
			adminUser(state);
			const dir = await accessDirectory(state);
			const out = v02.saveAddonAccess(v02State(state), id, request, dir);
			write(state);
			return out;
		},

		async previewAddonAccess(id, request) {
			await delay();
			const state = read();
			const me = adminUser(state);
			return v02.previewAddonAccess(
				id,
				request,
				await accessDirectory(state),
				me.id,
				state.v02
			);
		},

		async userShares(userId) {
			await delay();
			const state = read();
			adminUser(state);
			return v02.userShares(userId, await accessDirectory(state));
		},

		async userAddons(userId) {
			await delay();
			const state = read();
			adminUser(state);
			return v02.userAddons(v02State(state), userId, await accessDirectory(state));
		},

		async search(
			q: string,
			{ signal, ...options }: { cursor?: string; limit?: number; signal?: AbortSignal } = {}
		) {
			await delay();
			signal?.throwIfAborted();
			return v02.search(caller(read()), q, options);
		},

		async listTasks(since?: number) {
			await delay();
			return mockTasks.list(since);
		},

		async cancelTask(id: number) {
			await delay();
			mockTasks.cancel(id);
		},

		async retryTask(id: number) {
			await delay();
			return mockTasks.retry(id);
		},

		async listFavorites() {
			await delay();
			return v02.listFavorites(caller(read()));
		},

		async addFavorite(nodeId: string) {
			await delay();
			const state = read();
			v02.addFavorite(caller(state), nodeId);
			write(state);
		},

		async removeFavorite(nodeId: string) {
			await delay();
			const state = read();
			v02.removeFavorite(caller(state), nodeId);
			write(state);
		},

		async listRecent(options?: { cursor?: string; limit?: number }) {
			await delay();
			return v02.listRecent(caller(read()), options);
		},

		async nodeLinks(id: string) {
			await delay();
			return v02.nodeLinks(caller(read()), id);
		},

		async listArchive(id: string) {
			await delay();
			return v02.listArchive(caller(read()), id);
		},

		async storageReport(options?: { space?: number; olderThan?: StorageAge }) {
			await delay();
			return v02b.storageReport(caller(read()), options);
		},

		async storageFolder(id: string) {
			await delay();
			return v02b.storageFolder(caller(read()), id);
		},

		async storageDuplicates(options?: { space?: number; cursor?: string }) {
			await delay();
			const state = read();
			return v02b.storageDuplicates(caller(state), v02bState(state).hashes, options);
		},

		async historyChildren(spaceId: number, folderId: string | null, at: number) {
			await delay();
			hist.checkAt(at);
			const { state, history, ctx } =
				folderId === null ? historyOf(spaceId) : historyOf(undefined, folderId);
			if (folderId !== null && !tree.liveNode(state.files, ctx.spaceId, folderId).isDir) {
				throw new ApiError(404, 'not_found', 'No such folder');
			}
			const out = hist.children(history, ctx, folderId, at);
			write(state);
			return out;
		},

		async historyVersions(nodeId: string) {
			await delay();
			const { state, history, ctx } = historyOf(undefined, nodeId);
			const out = hist.versions(history, ctx, nodeId);
			write(state);
			return out;
		},

		historyVersionUrl: (nodeId: string, versionId: string, download?: boolean) =>
			`#mock-version-${nodeId}-${versionId}${download ? '-download' : ''}`,

		async historyActivity(
			spaceId: number,
			options?: { folder?: string; from?: number; to?: number; limit?: number }
		) {
			await delay();
			hist.checkActivity(options ?? {});
			const { state, history, ctx } = historyOf(spaceId);
			if (options?.folder !== undefined) {
				const folder = tree.liveNode(state.files, ctx.spaceId, options.folder);
				if (!folder.isDir) throw new ApiError(404, 'not_found', 'No such folder');
			}
			const out = hist.activity(history, ctx, options);
			write(state);
			return out;
		},

		async restoreVersion(nodeId: string, versionId: string) {
			await delay();
			const { state, history, ctx } = historyOf(undefined, nodeId);
			const out = hist.restoreVersion(history, ctx, nodeId, versionId);
			write(state);
			return out;
		},

		async restoreToDate(request: HistoryRestoreRequest) {
			await delay();
			hist.checkRestore(request);
			const { state, history, ctx } = historyOf(request.spaceId, request.nodeId);
			const out = hist.restore(history, ctx, request);
			write(state);
			return out;
		},

		async historyCount(nodeIds: string[]) {
			await delay();
			hist.checkCount(nodeIds);
			const state = read();
			// The ids may come from several spaces: each managed one counts its own,
			// a mounted space has no history, an unknown id counts nothing.
			const bySpace = new Map<number, string[]>();
			for (const id of nodeIds) {
				const node = state.files.nodes.find((n) => n.id === id);
				if (!node || mnt.mountById(state.mounts, node.spaceId)) continue;
				if (state.mode === 'mounted' || node.spaceId !== sessionUser(state).id) continue;
				bySpace.set(node.spaceId, [...(bySpace.get(node.spaceId) ?? []), id]);
			}
			const total = { versions: 0, bytes: 0 };
			for (const [spaceId, ids] of bySpace) {
				state.history ??= hist.emptyHistory();
				const part = hist.count(state.history, historyCtx(state, spaceId), ids);
				total.versions += part.versions;
				total.bytes += part.bytes;
			}
			write(state);
			return total;
		},

		async historyCountTrash() {
			await delay();
			const state = read();
			const me = sessionUser(state);
			if (state.mode === 'mounted') return { versions: 0, bytes: 0 };
			state.history ??= hist.emptyHistory();
			const out = hist.countTrash(state.history, historyCtx(state, me.id));
			write(state);
			return out;
		},

		async historyUsage() {
			await delay();
			const state = read();
			const me = sessionUser(state);
			state.history ??= hist.emptyHistory();
			const history = state.history;
			const line = (user: StoredUser) =>
				hist.usage(
					history,
					historyCtx(state, user.id, user.id),
					user.quotaBytes ?? null,
					user.id === me.id
				);
			// An administrator sees every personal space (others' with their bytes
			// only); anyone else their own, and not the total of the spaces
			// without a quota.
			const spaces =
				state.mode === 'mounted' ? [] : me.isAdmin ? state.users.map(line) : [line(me)];
			write(state);
			if (!me.isAdmin) return { spaces, unquotedBytes: null, unquotedMaxBytes: null };
			const unquoted = spaces
				.filter((s) => s.capBytes === null)
				.reduce((sum, s) => sum + s.bytes, 0);
			// The mock's disk: 2 TB, so the default cap is 200 GB.
			return { spaces, unquotedBytes: unquoted, unquotedMaxBytes: 200 * GB };
		},

		async createLink(request: CreateLinkRequest) {
			await delay();
			return links.create(linkCaller(read()), request);
		},

		async listLinks(options: { kind?: LinkKind; node?: string; cursor?: string } = {}) {
			await delay();
			return links.list(linkCaller(read()), options);
		},

		async updateLink(id: number, request: UpdateLinkRequest) {
			await delay();
			return links.update(linkCaller(read()), id, request);
		},

		async disableLink(id: number) {
			await delay();
			links.disableOwn(linkCaller(read()), id);
		},

		async linkUrl(id: number) {
			await delay();
			return links.url(linkCaller(read()), id);
		},

		async linkReceived(id: number, cursor?: string) {
			await delay();
			return links.received(linkCaller(read()), id, cursor);
		},

		async adminListLinks(options: { kind?: LinkKind; cursor?: string } = {}) {
			await delay();
			adminUser(read());
			return links.adminList(options);
		},

		async adminDisableLink(id: number) {
			await delay();
			adminUser(read());
			links.disableAny(id);
		},

		// The visitor's side: no session.
		async publicLink(token: string) {
			await delay();
			return links.publicLink(token);
		},

		async publicLinkPassword(token: string, password: string) {
			await delay();
			links.password(token, password);
		},

		async publicChildren(token: string, folder?: string) {
			await delay();
			return links.children(token, folder);
		},

		publicDownloadUrl: (token: string, node?: string) =>
			`#mock-public-download-${token}${node ? `-${node}` : ''}`,
		publicZipUrl: (token: string, folder?: string) =>
			`#mock-public-zip-${token}${folder ? `-${folder}` : ''}`,
		publicThumbnailUrl: (token: string, node: string, size: ThumbnailSize) =>
			`#mock-public-thumbnail-${token}-${node}-${size}`,
		publicContentUrl: (token: string, node: string) => `#mock-public-content-${token}-${node}`,
		publicRelatedUrl: (token: string, node: string, path: string) =>
			`#mock-public-related-${token}-${node}-${encodeURIComponent(path)}`,
		publicUploadEndpoint: (token: string) => `#mock-public-upload-${token}`,

		async saveHomeLayout(request: HomeLayoutRequest) {
			await delay();
			const state = read();
			const me = sessionUser(state);
			const layout = v02b.saveHomeLayout(v02bState(state), me.id, request);
			write(state);
			return layout;
		},

		// v0.6: each issue writes its mock in its own file (mock-teams/index.ts).
		teams: withBackupAlert(
			createMockTeams({
				delay,
				now,
				users: () => read().users,
				signedIn: () => sessionUser(read()),
				admin: () => adminUser(read())
			}),
			() => backup.alert()
		),
		// 1.4 (#23): the backup of the whole server (serverbackup/mock.ts).
		serverBackup: backup,
		// 1.3 (#8, #22): the section "My data" of My account (account/data/mock.ts).
		myData: createMockMyData({
			delay,
			now,
			nodeName: (id) => {
				try {
					const state = read();
					return tree.liveNode(state.files, sessionUser(state).id, id).name;
				} catch {
					return undefined;
				}
			}
		}),
		// v0.7 (#306): the directory and single sign-on (mock-directory.ts).
		directory: mockDirectory({
			delay,
			now,
			demo: options.demoAddons === 'directory' || options.demoEntra === 'onedirectory',
			...(options.demoEntra && options.demoEntra !== 'onedirectory'
				? {
						entra: {
							demo: options.demoEntra,
							secretSet: {
								get: () => v02State(read()).entraSecretSet === true,
								set: (set: boolean) => {
									const state = read();
									v02State(state).entraSecretSet = set;
									write(state);
								}
							}
						}
					}
				: {}),
			admin: () => adminUser(read()),
			ldapPasswordSet: {
				get: () => v02State(read()).ldapPasswordSet === true,
				set: (set) => {
					const state = read();
					v02State(state).ldapPasswordSet = set;
					write(state);
				}
			},
			ssoSecretSet: {
				get: () => v02State(read()).ssoSecretSet === true,
				set: (set) => {
					const state = read();
					v02State(state).ssoSecretSet = set;
					write(state);
				}
			},
			ssoPasswordOff: () => v02State(read()).settings?.sso?.linkedNoPassword === true,
			ssoLinkedAt: {
				get: () => v02State(read()).ssoLinkedAt ?? null,
				set: (at) => {
					const state = read();
					v02State(state).ssoLinkedAt = at;
					write(state);
				}
			},
			users: () => read().users,
			updateUser: (id, patch) => {
				const state = read();
				const user = state.users.find((u) => u.id === id);
				if (!user) return;
				Object.assign(user, patch);
				write(state);
			}
		})
	};
	return options.demoConfirm
		? withConfirmDemo(api, options.demoConfirm, now, globalThis.location?.search ?? '')
		: api;
}
