import { ApiError } from './client.ts';
import { PASSWORD_MAX, PASSWORD_MIN, passwordStrong } from '#lib/sharing/options.ts';
import type {
	LinkCreationDefault,
	LinkPermission,
	LinkPermissionSetting,
	CreateLinkRequest,
	CreateLinkResponse,
	FieldErrors,
	LinkItem,
	LinkKind,
	LinksResponse,
	PublicChildren,
	PublicItem,
	PublicLink,
	ReceivedFile,
	ReceivedFilesResponse,
	ShareLink,
	UpdateLinkRequest
} from './types.ts';

/*
 * Share and drop links in `npm run dev:mock` (v0.5, #245, #246), with the
 * rules of the contract the screens rely on: field errors, the states, the
 * neutral 404, the password, the download limit. Kept in memory: a reload
 * starts again from the demo. Fictional people and files only.
 *
 * Public demo tokens, for /s/<token>:
 *  - `demo-folder`: a shared folder "Photos vacances 2026" with a subfolder;
 *  - `demo-file`: a shared file "Annual report 2026.pdf", 2 downloads at most;
 *  - `demo-password`: a shared file behind the password MOCK_LINK_PASSWORD;
 *  - `demo-drop`: a drop link into "Devoirs à rendre", 2 files at most (1 received);
 *  - `demo-drop-many`: a drop link into "Photos de classe", no limit but 200 MB a
 *    file, 130 files received (the owner's list shows them 100 at a time);
 *  - `demo-expired`: an expired link (the neutral page);
 *  - `demo-locked`: a link whose creator lost the right to share its item
 *    (state `broken`, `optionsLocked`): its options no longer change.
 */

export const MOCK_LINK_PASSWORD = 'orrby-link';

const DAY = 24 * 60 * 60 * 1000;

/** The files `demo-drop-many` received: more than one page of the owner's list. */
const MANY_RECEIVED = 130;
const RECEIVED_PAGE = 100;
const SENDERS = ['Camille', 'Sam', null, 'Louise', 'Mehdi'];

/** Who calls, as the owner's routes see them. */
export interface LinkCaller {
	userId: number;
	username: string;
	isAdmin: boolean;
	/** The effective permission "Create links" of the caller (`linkPermissionOf`). */
	canCreateLinks: boolean;
	/** The item, when the caller may see it; `write` tells whether they may share it. */
	item(nodeId: string): (LinkItem & { write: boolean; trashed: boolean }) | null;
}

interface Row extends ShareLink {
	token: string;
	password: string | null;
	/** The public tree of a shared folder (demo only). */
	tree?: PublicItem[];
	childrenOf?: Record<string, string[]>;
}

/**
 * The permission "Create links" of a person, as the Go function
 * `sharing.CreateLinkPermission` decides it: an administrator, else the
 * person's own setting, else their groups (none before v0.6), else the
 * server's default.
 */
export function linkPermissionOf(
	isAdmin: boolean,
	setting: LinkPermissionSetting,
	serverDefault: LinkCreationDefault
): LinkPermission {
	if (isAdmin) return { setting, effective: true, source: 'admin' };
	if (setting !== 'default') return { setting, effective: setting === 'allowed', source: 'own' };
	return { setting, effective: serverDefault === 'everyone', source: 'default' };
}

const iso = (ms: number) => new Date(ms).toISOString();

function item(id: string, name: string, isDir: boolean, size = 0, mime = ''): PublicItem {
	return {
		id,
		name,
		isDir,
		size,
		mime,
		thumbnail: mime.startsWith('image/') ? 'ready' : 'none',
		modifiedAt: '2026-11-02T09:30:00Z'
	};
}

function linkItem(p: PublicItem, parentId: string | null = null): LinkItem {
	return {
		id: p.id,
		spaceId: 1,
		parentId,
		name: p.name,
		isDir: p.isDir,
		size: p.size,
		mime: p.mime
	};
}

function base(id: number, kind: LinkKind, now: number): ShareLink {
	return {
		id,
		kind,
		state: 'active',
		item: null,
		createdBy: { id: 1, username: 'alex' },
		createdAt: iso(now - 2 * DAY),
		expiresAt: iso(now + 5 * DAY),
		disabledAt: null,
		hasPassword: false,
		maxDownloads: null,
		downloads: 0,
		maxFiles: null,
		maxFileBytes: null,
		filesReceived: 0,
		lastReceivedAt: null,
		optionsLocked: false
	};
}

function demo(now: number): Row[] {
	const photos = item('demo-photos', 'Photos vacances 2026', true);
	const tree = [
		item('demo-beach', 'Plage.jpg', false, 3_400_000, 'image/jpeg'),
		item('demo-sunset', 'Sunset.png', false, 5_100_000, 'image/png'),
		item('demo-day2', 'Jour 2', true),
		item('demo-hike', 'Randonnée.jpg', false, 2_800_000, 'image/jpeg')
	];
	const report = item(
		'demo-report',
		'Annual report 2026.pdf',
		false,
		1_250_000,
		'application/pdf'
	);
	const invoice = item(
		'demo-invoice',
		'Facture électricité.pdf',
		false,
		180_000,
		'application/pdf'
	);
	const homework = item('demo-homework', 'Devoirs à rendre', true);
	return [
		{
			// Its creator lost the right to share it (owner's decision,
			// 2026-12-02): only turning it off is left.
			...base(7, 'share', now),
			item: linkItem(item('demo-budget', 'Budget équipe.xlsx', false, 64_000, 'text/csv')),
			token: 'demo-locked',
			password: MOCK_LINK_PASSWORD,
			hasPassword: true,
			state: 'broken',
			optionsLocked: true,
			createdAt: iso(now - DAY)
		},
		{
			...base(5, 'share', now),
			item: linkItem(photos),
			token: 'demo-folder',
			password: null,
			downloads: 3,
			tree: [photos, ...tree],
			childrenOf: {
				'demo-photos': ['demo-beach', 'demo-sunset', 'demo-day2'],
				'demo-day2': ['demo-hike']
			}
		},
		{
			...base(4, 'share', now),
			item: linkItem(report),
			token: 'demo-file',
			password: null,
			maxDownloads: 2,
			downloads: 1
		},
		{
			...base(3, 'share', now),
			item: linkItem(invoice),
			token: 'demo-password',
			password: MOCK_LINK_PASSWORD,
			hasPassword: true,
			expiresAt: null
		},
		{
			...base(2, 'drop', now),
			item: linkItem(homework),
			token: 'demo-drop',
			password: null,
			maxFiles: 2,
			maxFileBytes: 2 * 1024 ** 3,
			filesReceived: 1,
			lastReceivedAt: iso(now - 3 * 60 * 60 * 1000)
		},
		{
			...base(6, 'drop', now),
			item: linkItem(item('demo-class', 'Photos de classe', true)),
			token: 'demo-drop-many',
			password: null,
			maxFileBytes: 200 * 1024 ** 2,
			filesReceived: MANY_RECEIVED,
			lastReceivedAt: iso(now - 20 * 60 * 1000)
		},
		{
			...base(1, 'share', now),
			item: linkItem(
				item(
					'demo-old',
					'Old slides.pptx',
					false,
					9_000_000,
					'application/vnd.ms-powerpoint'
				)
			),
			token: 'demo-expired',
			password: null,
			state: 'expired',
			createdAt: iso(now - 40 * DAY),
			expiresAt: iso(now - 10 * DAY)
		}
	];
}

/** The field rules of CreateLinkRequest and UpdateLinkRequest (types.ts). */
export function linkFieldErrors(
	kind: LinkKind,
	request: UpdateLinkRequest,
	now: number
): FieldErrors {
	const fields: FieldErrors = {};
	if (request.expiresAt) {
		const at = Date.parse(request.expiresAt);
		if (Number.isNaN(at) || at <= now) fields.expiresAt = 'invalid';
		else if (at > now + 3653 * DAY) fields.expiresAt = 'too_long';
	}
	if (typeof request.password === 'string') {
		const length = [...request.password].length;
		if (length < PASSWORD_MIN) fields.password = 'too_short';
		else if (length > PASSWORD_MAX) fields.password = 'too_long';
		else if (!passwordStrong(request.password)) fields.password = 'weak';
	}
	const count = (value: number | null | undefined, max: number) =>
		value !== undefined &&
		value !== null &&
		(!Number.isInteger(value) || value < 1 || value > max);
	if (kind === 'share') {
		if (count(request.maxDownloads, 1_000_000)) fields.maxDownloads = 'invalid';
		if (request.maxFiles != null) fields.maxFiles = 'invalid';
		if (request.maxFileBytes != null) fields.maxFileBytes = 'invalid';
	} else {
		if (request.maxDownloads != null) fields.maxDownloads = 'invalid';
		if (count(request.maxFiles, 1_000_000)) fields.maxFiles = 'invalid';
		if (count(request.maxFileBytes, 1024 ** 4)) fields.maxFileBytes = 'invalid';
	}
	return fields;
}

function unavailable(): ApiError {
	return new ApiError(404, 'link_unavailable', 'This link does not work any more.');
}

function strip(row: Row): ShareLink {
	const link: Partial<Row> = structuredClone(row);
	delete link.token;
	delete link.password;
	delete link.tree;
	delete link.childrenOf;
	return link as ShareLink;
}

export class MockLinks {
	#rows: Row[] | null = null;
	#unlocked = new Set<string>();
	#now: () => number;

	constructor(now: () => number = Date.now) {
		this.#now = now;
	}

	get #all(): Row[] {
		this.#rows ??= demo(this.#now());
		return this.#rows;
	}

	#own(caller: LinkCaller, id: number): Row {
		const row = this.#all.find((r) => r.id === id && r.createdBy.id === caller.userId);
		if (!row) throw new ApiError(404, 'not_found', 'No such link.');
		return row;
	}

	#page(rows: Row[]): LinksResponse {
		return { links: rows.toSorted((a, b) => b.id - a.id).map(strip), cursor: null };
	}

	#url(row: Row): string {
		return `${globalThis.location?.origin ?? 'http://localhost'}/s/${row.token}`;
	}

	create(caller: LinkCaller, request: CreateLinkRequest): CreateLinkResponse {
		if (!caller.canCreateLinks) {
			throw new ApiError(403, 'link_not_allowed', 'You may not create links.');
		}
		const node = caller.item(request.nodeId);
		if (!node) throw new ApiError(404, 'not_found', 'No such item.');
		if (!node.write) throw new ApiError(403, 'forbidden', 'Sharing needs write access.');
		const now = this.#now();
		const fields = linkFieldErrors(request.kind, request, now);
		if (node.trashed || (request.kind === 'drop' && !node.isDir)) fields.nodeId = 'invalid';
		if (Object.keys(fields).length > 0) {
			throw new ApiError(422, 'validation', 'Invalid link', { fields });
		}
		const linked: LinkItem = {
			id: node.id,
			spaceId: node.spaceId,
			parentId: node.parentId,
			name: node.name,
			isDir: node.isDir,
			size: node.size,
			mime: node.mime
		};
		const id = Math.max(0, ...this.#all.map((r) => r.id)) + 1;
		const row: Row = {
			...base(id, request.kind, now),
			item: linked,
			createdBy: { id: caller.userId, username: caller.username },
			createdAt: iso(now),
			expiresAt: request.expiresAt === undefined ? iso(now + 7 * DAY) : request.expiresAt,
			hasPassword: Boolean(request.password),
			maxDownloads: request.maxDownloads ?? null,
			maxFiles: request.maxFiles ?? null,
			maxFileBytes: request.maxFileBytes ?? null,
			token: `mock-${id}-${Math.random().toString(36).slice(2, 10)}`,
			password: request.password ?? null
		};
		this.#all.push(row);
		return { link: strip(row), url: this.#url(row) };
	}

	/** A link of this person points to the item and still works (the `shared` mark of a node). */
	isShared(userId: number, nodeId: string): boolean {
		return this.#all.some(
			(r) => r.createdBy.id === userId && r.item?.id === nodeId && r.state === 'active'
		);
	}

	list(caller: LinkCaller, options: { kind?: LinkKind; node?: string } = {}): LinksResponse {
		return this.#page(
			this.#all.filter(
				(r) =>
					r.createdBy.id === caller.userId &&
					(!options.kind || r.kind === options.kind) &&
					(!options.node || r.item?.id === options.node)
			)
		);
	}

	update(caller: LinkCaller, id: number, request: UpdateLinkRequest): ShareLink {
		const row = this.#own(caller, id);
		if (row.state === 'disabled')
			throw new ApiError(409, 'link_disabled', 'This link is disabled.');
		if (row.optionsLocked)
			throw new ApiError(
				403,
				'link_options_locked',
				'You can no longer share this item. You can still turn this link off.'
			);
		const fields = linkFieldErrors(row.kind, request, this.#now());
		if (Object.keys(fields).length > 0) {
			throw new ApiError(422, 'validation', 'Invalid link', { fields });
		}
		if (request.expiresAt !== undefined) row.expiresAt = request.expiresAt;
		if (request.password !== undefined) {
			row.password = request.password;
			row.hasPassword = request.password !== null;
			this.#unlocked.delete(row.token);
		}
		if (request.maxDownloads !== undefined) row.maxDownloads = request.maxDownloads;
		if (request.maxFiles !== undefined) row.maxFiles = request.maxFiles;
		if (request.maxFileBytes !== undefined) row.maxFileBytes = request.maxFileBytes;
		this.#restate(row);
		return strip(row);
	}

	#restate(row: Row): void {
		if (row.state === 'disabled' || row.state === 'broken') return;
		const now = this.#now();
		if (row.expiresAt !== null && Date.parse(row.expiresAt) <= now) row.state = 'expired';
		else if (row.maxDownloads !== null && row.downloads >= row.maxDownloads)
			row.state = 'exhausted';
		else if (row.maxFiles !== null && row.filesReceived >= row.maxFiles)
			row.state = 'exhausted';
		else row.state = 'active';
	}

	disable(row: Row): void {
		if (row.state === 'disabled') return;
		row.state = 'disabled';
		row.disabledAt = iso(this.#now());
	}

	disableOwn(caller: LinkCaller, id: number): void {
		this.disable(this.#own(caller, id));
	}

	disableAny(id: number): void {
		const row = this.#all.find((r) => r.id === id);
		if (!row) throw new ApiError(404, 'not_found', 'No such link.');
		this.disable(row);
	}

	url(caller: LinkCaller, id: number): { url: string } {
		const row = this.#own(caller, id);
		if (row.state === 'disabled')
			throw new ApiError(409, 'link_disabled', 'This link is disabled.');
		return { url: this.#url(row) };
	}

	received(caller: LinkCaller, id: number, cursor?: string): ReceivedFilesResponse {
		const row = this.#own(caller, id);
		if (row.kind !== 'drop') {
			throw new ApiError(422, 'validation', 'Not a drop link', { fields: { id: 'invalid' } });
		}
		const now = this.#now();
		const folder = row.item?.id ?? '';
		const make = (n: number): ReceivedFile => {
			const name = `IMG_${String(4000 + n).padStart(4, '0')}.jpg`;
			return {
				// Every seventh was deleted for good since: the owner's list still has its line.
				node:
					n % 7 === 6
						? null
						: {
								id: `demo-recv-${n}`,
								spaceId: 1,
								parentId: folder,
								name,
								isDir: false,
								size: 2_400_000 + n * 1000,
								mime: 'image/jpeg'
							},
				uploaderName: SENDERS[n % SENDERS.length],
				receivedAt: iso(now - 20 * 60 * 1000 - n * 17 * 60 * 1000),
				size: 2_400_000 + n * 1000
			};
		};
		if (row.token === 'demo-drop-many') {
			const start = Number(cursor ?? 0) || 0;
			const end = Math.min(MANY_RECEIVED, start + RECEIVED_PAGE);
			return {
				files: Array.from({ length: end - start }, (_, i) => make(start + i)),
				cursor: end < MANY_RECEIVED ? String(end) : null
			};
		}
		const files =
			row.token === 'demo-drop'
				? [
						{
							node: {
								id: 'demo-essay',
								spaceId: 1,
								parentId: 'demo-homework',
								name: 'Exposé histoire - Sam.pdf',
								isDir: false,
								size: 420_000,
								mime: 'application/pdf'
							},
							uploaderName: 'Sam',
							receivedAt: iso(now - 3 * 60 * 60 * 1000),
							size: 420_000
						}
					]
				: [];
		return { files, cursor: null };
	}

	adminList(options: { kind?: LinkKind } = {}): LinksResponse {
		return this.#page(this.#all.filter((r) => !options.kind || r.kind === options.kind));
	}

	/** The usable link of a token, else the neutral 404; 401 until its password is given. */
	#public(token: string, needPassword = true): Row {
		const row = this.#all.find((r) => r.token === token);
		if (!row) throw unavailable();
		this.#restate(row);
		if (row.state !== 'active') throw unavailable();
		if (needPassword && row.password !== null && !this.#unlocked.has(token)) {
			throw new ApiError(401, 'link_password_required', 'This link needs its password.');
		}
		return row;
	}

	publicLink(token: string): PublicLink {
		const row = this.#public(token, false);
		if (row.password !== null && !this.#unlocked.has(token)) {
			return { passwordRequired: true, kind: row.kind };
		}
		if (row.kind === 'drop') {
			return {
				passwordRequired: false,
				kind: 'drop',
				folderName: row.item?.name ?? '',
				maxFileBytes: row.maxFileBytes,
				filesLeft: row.maxFiles === null ? null : row.maxFiles - row.filesReceived,
				expiresAt: row.expiresAt
			};
		}
		const shared = row.tree?.[0] ?? {
			...item(row.item?.id ?? '', row.item?.name ?? '', row.item?.isDir ?? false),
			size: row.item?.size ?? 0,
			mime: row.item?.mime ?? ''
		};
		return {
			passwordRequired: false,
			kind: 'share',
			item: shared,
			expiresAt: row.expiresAt,
			downloadsLimited: row.maxDownloads !== null
		};
	}

	password(token: string, password: string): void {
		const row = this.#public(token, false);
		if (row.password !== null && row.password !== password) {
			throw new ApiError(403, 'link_password_wrong', 'Wrong password.');
		}
		this.#unlocked.add(token);
	}

	children(token: string, folder?: string): PublicChildren {
		const row = this.#public(token);
		const tree = row.tree;
		const root = tree?.[0];
		if (row.kind !== 'share' || !tree || !root || !row.childrenOf) throw unavailable();
		const byId = new Map(tree.map((t) => [t.id, t]));
		const target = byId.get(folder ?? root.id);
		if (!target?.isDir) throw unavailable();
		const path = [root];
		if (target.id !== root.id) path.push(target);
		return {
			folder: target,
			path: path.map((p) => ({ id: p.id, name: p.name })),
			items: (row.childrenOf[target.id] ?? []).flatMap((id) => byId.get(id) ?? []),
			truncated: false
		};
	}

	/** One counted download (the mock's links lead nowhere): the third of `demo-file` is refused. */
	download(token: string): void {
		const row = this.#public(token);
		if (row.kind !== 'share') throw unavailable();
		row.downloads += 1;
		this.#restate(row);
	}
}
