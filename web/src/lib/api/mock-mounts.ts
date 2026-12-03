/*
 * The mounted spaces of the mock API: existing folders of the server, shown
 * as they are (phase 3bis, contract PR #92). Pure functions on a plain state
 * so the mock keeps it in sessionStorage with the rest and tests can read it.
 * A scan is simulated by the clock: `settle` moves a scanning space forward
 * (files indexed so far) and finishes it when its time is up.
 */
import { folderName, mountNameCode as nameCode } from '#lib/storage/mounts.ts';
import { ApiError } from './client.ts';
import type { FilesState } from './mock-files.ts';
import type {
	AccessLevel,
	AddMountRequest,
	AdminMount,
	CheckFinding,
	FieldErrors,
	Mount,
	MountAccess,
	MountScan,
	MountState,
	Space,
	SpaceScan,
	UpdateMountRequest,
	User,
	WatchState
} from './types.ts';

/** Mounted spaces have ids of their own, far from the users' (a personal space has its owner's id). */
export const MOCK_MOUNT_ID_BASE = 100;
/** How long a scan takes in the mock, unless a space says otherwise. */
export const SCAN_MS = 6000;

const MB = 1024 ** 2;

/** One mounted space as the mock remembers it. */
export interface MockMount {
	/** Also the id of its space. */
	id: number;
	name: string;
	path: string;
	readOnly: boolean;
	showHidden: boolean;
	access: MountAccess[];
	state: MountState;
	/** Files the whole folder holds: what a finished scan indexes. */
	totalFiles: number;
	/** Files indexed so far. */
	files: number;
	dirs: number;
	bytes: number;
	skipped: Partial<Record<string, number>>;
	watch: WatchState;
	/** Epoch ms; null before the first scan. */
	startedAt: number | null;
	finishedAt: number | null;
	/** How long this scan takes, in ms. */
	scanMs: number;
	/** The file system is read-only on the server. */
	readOnlyFs: boolean;
	/** Why the folder is gone, with state `offline`. */
	problem?: 'missing' | 'not_dir';
}

export interface MockMounts {
	list: MockMount[];
	nextId: number;
}

export const emptyMounts = (): MockMounts => ({ list: [], nextId: MOCK_MOUNT_ID_BASE });

/** The mount whose space has this id. */
export const mountById = (mounts: MockMounts, id: number): MockMount | undefined =>
	mounts.list.find((mount) => mount.id === id);

/** The folders the server finds under /mnt (`mountedSpaceId` set once one is used). */
export function availableFolders(mounts: MockMounts, folders: readonly Mount[]): Mount[] {
	return folders.map((folder) => {
		const used = mounts.list.find((mount) => mount.path === folder.path);
		return used ? { ...folder, mountedSpaceId: used.id } : { ...folder };
	});
}

/** Moves the scans forward to `nowMs`: files indexed so far, then ready. */
export function settle(mounts: MockMounts, nowMs: number): void {
	for (const mount of mounts.list) {
		if (mount.state !== 'scanning' || mount.startedAt === null) continue;
		const elapsed = nowMs - mount.startedAt;
		if (elapsed >= mount.scanMs) {
			mount.state = 'ready';
			mount.files = mount.totalFiles;
			mount.finishedAt = mount.startedAt + mount.scanMs;
		} else {
			mount.files = Math.floor((mount.totalFiles * Math.max(0, elapsed)) / mount.scanMs);
		}
	}
}

function spaceScanOf(mount: MockMount): SpaceScan {
	return { state: mount.state, files: mount.files };
}

const iso = (ms: number | null): string | null => (ms === null ? null : new Date(ms).toISOString());

function scanOf(mount: MockMount): MountScan {
	return {
		...spaceScanOf(mount),
		dirs: mount.dirs,
		bytes: mount.bytes,
		skipped: { ...mount.skipped },
		startedAt: iso(mount.startedAt),
		finishedAt: mount.state === 'scanning' ? null : iso(mount.finishedAt),
		watch: mount.watch,
		...(mount.state === 'offline' && mount.problem ? { problem: mount.problem } : {})
	};
}

export function adminMount(mount: MockMount): AdminMount {
	return {
		id: mount.id,
		name: mount.name,
		path: mount.path,
		readOnly: mount.readOnly,
		showHidden: mount.showHidden,
		access: mount.access.map((entry) => ({ ...entry })),
		scan: scanOf(mount)
	};
}

/** The caller's level at the root: admins have everything, others what the list grants; read-only caps at `read`. */
export function accessOf(mount: MockMount, user: Pick<User, 'id' | 'isAdmin'>): AccessLevel | null {
	const entry = mount.access.find((item) => item.userId === user.id);
	const level: AccessLevel | null = user.isAdmin ? 'full' : (entry?.level ?? null);
	if (level === null) return null;
	return mount.readOnly && (level === 'write' || level === 'full') ? 'read' : level;
}

export function spaceOf(mount: MockMount, files: FilesState, access: AccessLevel): Space {
	return {
		id: mount.id,
		kind: 'mounted',
		name: mount.name,
		readOnly: mount.readOnly,
		access,
		usedBytes: files.nodes.reduce((sum, n) => (n.spaceId === mount.id ? sum + n.size : sum), 0),
		quotaBytes: null,
		history: false,
		scan: spaceScanOf(mount)
	};
}

/** What a write in this space answers: read-only 403, a missing folder 503. Null when it may go on. */
export function writeRefusal(mount: MockMount): ApiError | null {
	if (mount.state === 'offline') {
		return new ApiError(503, 'space_offline', 'The folder is not available');
	}
	if (mount.readOnly) return new ApiError(403, 'forbidden', 'This space is read-only');
	return null;
}

/* ---- Rules of the add form (the server's 422 codes) ---- */

export function mountNameCode(
	mounts: MockMounts,
	name: string,
	exceptId?: number
): 'required' | 'too_long' | 'taken' | null {
	return nameCode(
		name,
		mounts.list.filter((m) => m.id !== exceptId).map((m) => m.name)
	);
}

function accessCodes(
	access: readonly MountAccess[],
	users: readonly Pick<User, 'id'>[],
	fields: FieldErrors
): void {
	access.forEach((entry, index) => {
		if (!users.some((user) => user.id === entry.userId))
			fields[`access.${index}.userId`] = 'invalid';
		if (entry.level !== 'read' && entry.level !== 'write')
			fields[`access.${index}.level`] = 'invalid';
	});
}

export function validation(fields: FieldErrors): ApiError {
	return new ApiError(422, 'validation', 'Some fields are invalid', { fields });
}

/** The 422 of POST /admin/storage/mounts, or nothing. */
export function checkAdd(
	mounts: MockMounts,
	folders: readonly Mount[],
	users: readonly Pick<User, 'id'>[],
	request: AddMountRequest
): FieldErrors {
	const fields: FieldErrors = {};
	const path = (request.path ?? '').trim();
	const folder = folders.find((item) => item.path === path);
	if (path === '') fields.path = 'required';
	else if (!path.startsWith('/')) fields.path = 'bad_path';
	else if (!path.startsWith('/mnt/')) fields.path = 'not_under_mounts';
	else if (!folder) fields.path = 'missing';
	else if (mounts.list.some((m) => m.path === path)) fields.path = 'taken';
	else if (folder.problem) fields.path = folder.problem;
	const name = (request.name ?? '').trim() === '' ? folderName(path) : request.name;
	const code = fields.path ? null : mountNameCode(mounts, name);
	if (code) fields.name = code;
	accessCodes(request.access ?? [], users, fields);
	return fields;
}

export function checkUpdate(
	mounts: MockMounts,
	id: number,
	users: readonly Pick<User, 'id'>[],
	request: UpdateMountRequest
): FieldErrors {
	const fields: FieldErrors = {};
	if (request.name !== undefined) {
		const code = mountNameCode(mounts, request.name, id);
		if (code) fields.name = code;
	}
	accessCodes(request.access ?? [], users, fields);
	return fields;
}

/* ---- Creating, scanning ---- */

/** A small fictional tree, so that a new space has something to browse. */
function seedFiles(files: FilesState, spaceId: number, nowMs: number, hidden: boolean): void {
	const at = (minutesAgo: number) => new Date(nowMs - minutesAgo * 60_000).toISOString();
	const make = (
		parentId: string | null,
		name: string,
		minutes: number,
		size?: number
	): string => {
		const id = `m${spaceId}-${files.nextId++}`;
		const ext = name.includes('.') ? name.split('.').pop()!.toLowerCase() : '';
		files.nodes.push({
			id,
			spaceId,
			parentId,
			name,
			isDir: size === undefined,
			size: size ?? 0,
			mime:
				size === undefined ? '' : ext === 'jpg' ? 'image/jpeg' : 'application/octet-stream',
			createdAt: at(minutes + 4000),
			modifiedAt: at(minutes),
			trashedAt: null,
			trashRootId: null
		});
		return id;
	};
	const archive = make(null, '2025', 9000);
	make(archive, 'IMG_0001.jpg', 9100, 4.2 * MB);
	make(archive, 'IMG_0002.jpg', 9101, 3.8 * MB);
	const recent = make(null, '2026', 300);
	make(recent, 'IMG_0412.jpg', 320, 5.1 * MB);
	make(recent, 'IMG_0413.jpg', 321, 4.7 * MB);
	make(recent, 'notes.txt', 340, 2048);
	make(null, 'index.txt', 20000, 4096);
	if (hidden) make(null, '.stignore', 20000, 512);
}

export interface NewMountInput {
	path: string;
	name: string;
	readOnly: boolean;
	showHidden: boolean;
	access: MountAccess[];
	readOnlyFs?: boolean;
}

/** Adds a space; its first scan starts at `nowMs`. */
export function addMock(
	mounts: MockMounts,
	files: FilesState,
	input: NewMountInput,
	nowMs: number,
	options: { totalFiles?: number; scanMs?: number } = {}
): MockMount {
	const path = input.path.trim();
	const name = input.name.trim() === '' ? folderName(path) : input.name.trim();
	const total = options.totalFiles ?? 1200 + (path.length % 7) * 900;
	const mount: MockMount = {
		id: mounts.nextId++,
		name,
		path,
		readOnly: input.readOnlyFs ? true : input.readOnly,
		showHidden: input.showHidden,
		access: input.access.map((entry) => ({ ...entry })),
		state: 'scanning',
		totalFiles: total,
		files: 0,
		dirs: Math.round(total / 14),
		bytes: total * 3.4 * MB,
		skipped: { hidden: input.showHidden ? 0 : Math.round(total / 40), symlink: 2 },
		watch: 'on',
		startedAt: nowMs,
		finishedAt: null,
		scanMs: options.scanMs ?? SCAN_MS,
		readOnlyFs: input.readOnlyFs ?? false
	};
	mounts.list.push(mount);
	seedFiles(files, mount.id, nowMs, input.showHidden);
	return mount;
}

/** Applies an update; absent fields keep their value. */
export function updateMock(mount: MockMount, request: UpdateMountRequest): void {
	if (request.name !== undefined) mount.name = request.name.trim();
	if (request.readOnly !== undefined) mount.readOnly = mount.readOnlyFs ? true : request.readOnly;
	if (request.showHidden !== undefined) mount.showHidden = request.showHidden;
	if (request.access !== undefined) mount.access = request.access.map((entry) => ({ ...entry }));
}

/** Forgets a space and its index; the folder stays on the disk. */
export function removeMock(mounts: MockMounts, files: FilesState, id: number): void {
	mounts.list = mounts.list.filter((mount) => mount.id !== id);
	files.nodes = files.nodes.filter((node) => node.spaceId !== id);
}

/**
 * A rescan. An `offline` folder that is back, an `error` or a `ready` space
 * scan again; a `suspect_empty` one only with `confirmEmpty` (nothing is
 * removed until an admin says the folder is meant to be empty).
 */
export function rescanMock(mount: MockMount, nowMs: number, confirmEmpty: boolean): void {
	if (mount.state === 'scanning') return;
	if (mount.state === 'suspect_empty' && !confirmEmpty) return;
	mount.state = 'scanning';
	mount.startedAt = nowMs;
	mount.finishedAt = null;
	mount.scanMs = SCAN_MS;
	mount.files = 0;
	delete mount.problem;
}

/* ---- The checkup lines of a mounted space ---- */

export const MOCK_WATCH_LIMIT = 8192;

/** The lines the server sends for one space (internal/checkup/mounts.go). */
export function mountFindings(mount: MockMount): CheckFinding[] {
	const base = { spaceId: mount.id, name: mount.name };
	const id = (check: string) => `mount.${mount.id}.${check}` as CheckFinding['id'];
	const skipped = (reason: string): CheckFinding => ({
		id: id(reason),
		status: 'unchecked',
		reason: 'skipped',
		params: base
	});
	if (mount.state === 'offline') {
		return [
			{
				id: id('present'),
				status: 'problem',
				reason: mount.problem ?? 'offline',
				params: base
			},
			...['readable', 'writable', 'indexed', 'watch'].map(skipped)
		];
	}
	if (mount.state === 'suspect_empty') {
		return [
			{ id: id('present'), status: 'problem', reason: 'suspect_empty', params: base },
			...['readable', 'writable', 'indexed', 'watch'].map(skipped)
		];
	}
	const lines: CheckFinding[] = [
		{ id: id('present'), status: 'ok', params: base },
		{ id: id('readable'), status: 'ok', params: base },
		mount.readOnly
			? { id: id('writable'), status: 'unchecked', reason: 'read_only_space', params: base }
			: { id: id('writable'), status: 'ok', params: base }
	];
	if (mount.state === 'scanning' || mount.state === 'pending') {
		lines.push({
			id: id('indexed'),
			status: 'unchecked',
			reason: 'scanning',
			params: { ...base, files: mount.files }
		});
	} else if (mount.state === 'error') {
		lines.push({
			id: id('indexed'),
			status: 'problem',
			reason: 'error',
			params: { ...base, error: 'denied' }
		});
	} else {
		lines.push({
			id: id('indexed'),
			status: 'ok',
			params: { ...base, files: mount.files, dirs: mount.dirs, bytes: mount.bytes }
		});
	}
	if (mount.watch === 'partial') {
		lines.push({
			id: id('watch'),
			status: 'warning',
			reason: 'partial',
			params: { ...base, watches: MOCK_WATCH_LIMIT, limit: MOCK_WATCH_LIMIT }
		});
	} else if (mount.watch === 'unsupported') {
		lines.push({
			id: id('watch'),
			status: 'warning',
			reason: 'unsupported',
			params: { ...base, fsType: 'cifs' }
		});
	} else {
		lines.push({ id: id('watch'), status: 'ok', params: base });
	}
	return lines;
}

/**
 * The lines of the folders the wizard is about to mount (POST /setup/checkup
 * with `mounts`): ids `mount.<n>.*` in the order of the request, nothing
 * scanned yet. A folder the server cannot read says so on `readable`; one
 * with hidden files and links says what the scan will leave out.
 */
export function setupMountFindings(
	chosen: readonly { path: string; readOnly: boolean }[],
	folders: readonly Mount[]
): CheckFinding[] {
	return chosen.flatMap((choice, index) => {
		const spaceId = MOCK_MOUNT_ID_BASE + index;
		const base = { spaceId, name: folderName(choice.path) };
		const id = (check: string) => `mount.${spaceId}.${check}` as CheckFinding['id'];
		const line = (
			check: string,
			status: CheckFinding['status'],
			reason?: string,
			params: CheckFinding['params'] = base
		): CheckFinding => ({ id: id(check), status, ...(reason ? { reason } : {}), params });
		const skipped = (checks: string[]) =>
			checks.map((check) => line(check, 'unchecked', 'skipped'));
		const folder = folders.find((item) => item.path === choice.path);
		if (!folder) return [line('present', 'problem', 'missing'), ...skipped(['readable'])];
		if (folder.problem === 'denied') {
			return [
				line('present', 'ok'),
				line('readable', 'problem', 'denied', { ...base, error: 'permission denied' }),
				...skipped(['writable', 'indexed', 'watch'])
			];
		}
		if (folder.problem) {
			return [line('present', 'problem', folder.problem), ...skipped(['readable'])];
		}
		const writable =
			choice.readOnly || folder.readOnlyFs
				? line('writable', 'unchecked', 'read_only_space')
				: line('writable', 'ok');
		const indexed =
			folder.name === 'photos'
				? line('indexed', 'warning', 'skipped', {
						...base,
						files: 18432,
						skipped: { hidden: 212, symlink: 3 }
					})
				: line('indexed', 'unchecked', 'scanning', { ...base, files: 0 });
		const watch =
			folder.name === 'archive-usb'
				? line('watch', 'warning', 'unsupported', { ...base, fsType: 'cifs' })
				: line('watch', 'ok');
		return [line('present', 'ok'), line('readable', 'ok'), writable, indexed, watch];
	});
}
