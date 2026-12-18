import type {
	AddonAccessRequest,
	Api,
	ApiErrorBody,
	CheckFinding,
	ConfirmHow,
	CopyConflict,
	ErrorCode,
	FieldErrors,
	MoveConflict,
	ServerErrorCode
} from '#lib/api/types.ts';
import { createHttpMyData } from '#lib/account/data/client.ts';
import { createHttpServerBackup } from '#lib/serverbackup/client.ts';
import { createHttpDirectory } from './directory/index.ts';
import { createHttpTeams } from './teams/index.ts';

/** An error answer of the API, or a failure to reach it. */
export class ApiError extends Error {
	readonly status: number;
	readonly code: ErrorCode;
	readonly fields: FieldErrors | undefined;
	/** Only with `storage_test_failed`: the lines of the S3 test that failed. */
	readonly findings: CheckFinding[] | undefined;
	/** Seconds to wait, from the `Retry-After` header of a 429. */
	readonly retryAfter: number | undefined;
	/** Only with `before_floor`: the floor of the space's history, in Unix seconds. */
	readonly floor: number | undefined;
	/** Only with `invalid_code` at the code step of a sign-in. */
	readonly attemptsLeft: number | undefined;
	/** Only with `confirm_required` on a session: how to confirm (types.ts, `ConfirmHow`). */
	readonly confirm: ConfirmHow | undefined;
	/** 1.3: the numbers and the reason some import errors carry (`ErrorDetails`), flat in the body. */
	readonly details: ErrorDetails | undefined;
	/** 1.8, only with a move's `name: taken`: the item already there (types.ts, `MoveConflict`). */
	readonly conflict: MoveConflict | undefined;
	/** 1.8, only with a copy's `name: taken`: every source whose name is taken in the target (types.ts, `CopyConflict`). */
	readonly conflicts: CopyConflict[] | undefined;

	constructor(
		status: number,
		code: ErrorCode,
		message: string,
		options: {
			fields?: FieldErrors;
			retryAfter?: number;
			findings?: CheckFinding[];
			floor?: number;
			attemptsLeft?: number;
			confirm?: ConfirmHow;
			details?: ErrorDetails;
			conflict?: MoveConflict;
			conflicts?: CopyConflict[];
		} = {}
	) {
		super(message);
		this.name = 'ApiError';
		this.status = status;
		this.code = code;
		this.fields = options.fields;
		this.findings = options.findings;
		this.retryAfter = options.retryAfter;
		this.floor = options.floor;
		this.attemptsLeft = options.attemptsLeft;
		this.confirm = options.confirm;
		this.details = options.details;
		this.conflict = options.conflict;
		this.conflicts = options.conflicts;
	}
}

/** The extra fields of an import's error (types.ts, `ApiErrorBody`): only the ones the answer had. */
export interface ErrorDetails {
	reason?: string;
	need?: number;
	used?: number;
	limit?: number;
	unit?: string;
	existing?: number;
	adding?: number;
	/**
	 * Only with `calendar_too_many`, `calendar_too_much_text`, `reminders_too_many` and
	 * `reminders_too_much_text` met in someone else's calendar or list (1.9.0): the owner
	 * who pays, sent in the error's `details`.
	 */
	owner?: string;
	/** Only with `move_refused` (1.10.0): which rule refused the storage move (`StorageMoveRefusal`). */
	refusal?: string;
	/** Only with `move_refused` `object_too_large` (1.10.0): the file too large for the new storage. */
	name?: string;
}

/** The numbers and the reason of an error body, or undefined when it has none. */
function errorDetails(error: Record<string, unknown>): ErrorDetails | undefined {
	const details: ErrorDetails = {};
	for (const key of ['need', 'used', 'limit', 'existing', 'adding'] as const) {
		if (typeof error[key] === 'number') details[key] = error[key];
	}
	for (const key of ['reason', 'unit'] as const) {
		if (typeof error[key] === 'string') details[key] = error[key];
	}
	const nested = error.details;
	if (typeof nested === 'object' && nested !== null) {
		const owner = (nested as Record<string, unknown>).owner;
		if (typeof owner === 'string' && owner !== '') details.owner = owner;
		const refusal = (nested as Record<string, unknown>).refusal;
		if (typeof refusal === 'string' && refusal !== '') details.refusal = refusal;
		const name = (nested as Record<string, unknown>).name;
		if (typeof name === 'string' && name !== '') details.name = name;
	}
	return Object.keys(details).length > 0 ? details : undefined;
}

/** Seconds from a `Retry-After` header. The HTTP-date form is not used by Orrby. */
function parseRetryAfter(value: string | null): number | undefined {
	if (value === null || !/^\d+$/.test(value.trim())) return undefined;
	return Number(value);
}

/**
 * Turns an error response into an ApiError. A body that is not the
 * documented JSON (a proxy's HTML page, an empty 502) becomes `unknown`.
 */
export async function parseError(response: Response, address?: string): Promise<ApiError> {
	const error = await parseErrorBody(response);
	reportAddonNotFound(error.status, error.code, address ?? response.url);
	return error;
}

async function parseErrorBody(response: Response): Promise<ApiError> {
	const retryAfter = parseRetryAfter(response.headers.get('Retry-After'));
	const body = await response.json().then(
		(value) => value as (Partial<ApiErrorBody> & { findings?: CheckFinding[] }) | null,
		() => null
	);
	const error = body?.error;
	if (error && typeof error.code === 'string') {
		return new ApiError(response.status, error.code as ServerErrorCode, error.message ?? '', {
			fields: error.fields,
			// The lines of a failed test sit in the error or beside it.
			findings: error.findings ?? body?.findings,
			retryAfter,
			floor: typeof error.floor === 'number' ? error.floor : undefined,
			attemptsLeft: error.attemptsLeft,
			confirm: error.confirm,
			conflict: error.conflict,
			conflicts: error.conflicts,
			details: errorDetails(error as unknown as Record<string, unknown>)
		});
	}
	return new ApiError(response.status, 'unknown', response.statusText || 'Request failed', {
		retryAfter
	});
}

export const API_BASE = '/api/v1';

/** The header that carries the setup code (types.ts). */
export const SETUP_CODE_HEADER = 'X-Setup-Code';

let passwordChangeRequired: () => void = () => {};

/**
 * Called when the server answers 403 `password_change_required` (a temporary
 * password from `orrby admin reset-password` must be changed first): the
 * session store marks the account, and the app leads to Account.
 */
export function onPasswordChangeRequired(handler: () => void): void {
	passwordChangeRequired = handler;
}

let originRefused: () => void = () => {};

/**
 * Called when a change (a request other than GET) is refused for coming from
 * another address than the one Orrby is set to (403 `forbidden`, reason
 * `cross_origin`, #90 and #95). The session store reads `/auth/me` again, so
 * that the banner of the app tells which address to open.
 */
export function onOriginRefused(handler: () => void): void {
	originRefused = handler;
}

let addonNotFound: () => void = () => {};

/**
 * Tells the 404 `addon_not_found` of a component's route to the hook of
 * `onAddonNotFound`. Every client of a component calls it (through
 * `parseError`, or by hand when it reads its answers itself). `address` is
 * where the request went: the administration routes (`/admin/addons/...`)
 * answer the same for an unknown id, which is not a component that left. An
 * empty address (a mock) counts as a component's route.
 */
export function reportAddonNotFound(status: number, code: string, address: string): void {
	if (status !== 404 || code !== 'addon_not_found') return;
	if (address.includes('/admin/')) return;
	addonNotFound();
}

/**
 * Called when a component's route answers 404 `addon_not_found` (#78): the
 * component was removed, or closed to this account, since the page last read
 * `/auth/me`. The session store reads the menu again.
 */
export function onAddonNotFound(handler: () => void): void {
	addonNotFound = handler;
}

/** How many confirmations were made in this page: a request refused after a newer one replays without asking. */
let confirmations = 0;

let askToConfirm: ((how: ConfirmHow) => Promise<boolean>) | null = null;

/**
 * The window that confirms a session (#329). Registered once by the session
 * code: it takes how to confirm and answers true once the server accepted the
 * confirmation, false when the person gave up.
 */
export function onConfirmRequired(handler: ((how: ConfirmHow) => Promise<boolean>) | null): void {
	askToConfirm = handler;
}

/** True for the error of a request whose confirmation window was closed. */
export function isCancelled(error: unknown): boolean {
	return error instanceof ApiError && error.code === 'cancelled';
}

/**
 * The one place that handles `confirm_required` (#329): the refused request
 * opens the confirmation window, waits for its outcome, then is replayed
 * once, the same way. Closing the window fails the request as `cancelled`.
 * A second refusal after a confirmation is the answer: it never opens the
 * window again, so a server that keeps refusing cannot make a loop.
 */
export async function retryAfterConfirm<T>(
	run: () => Promise<T>,
	/** The request's own abort signal: given up while the window was open, it is not replayed. */
	signal?: AbortSignal
): Promise<T> {
	const confirmationsBefore = confirmations;
	try {
		return await run();
	} catch (error) {
		if (
			!(error instanceof ApiError) ||
			error.code !== 'confirm_required' ||
			!error.confirm ||
			!askToConfirm
		)
			throw error;
		// Refused before a confirmation that was made while the answer was on its way:
		// the person already confirmed, so replay without asking a second time.
		if (confirmations === confirmationsBefore) {
			if (!(await askToConfirm(error.confirm))) throw cancelledError();
			confirmations++;
		}
		if (signal?.aborted) throw cancelledError();
		return await run();
	}
}

/**
 * Opens the confirmation window now, before a request whose answer cannot be
 * read (a form posted into a frame, a link the browser downloads): resolves
 * once the server accepted the confirmation, fails as `cancelled` when the
 * person gave up.
 */
export async function confirmNow(how: ConfirmHow): Promise<void> {
	if (!askToConfirm) {
		throw new ApiError(403, 'confirm_required', 'This action asks to confirm who you are');
	}
	if (!(await askToConfirm(how))) throw cancelledError();
	confirmations++;
}

function cancelledError(): ApiError {
	return new ApiError(0, 'cancelled', 'The confirmation was cancelled');
}

/**
 * The JSON body of a 2xx answer, or `undefined` when it has none: a 204, but
 * also a 202 (`POST /setup/restore` answers 202 with an empty body, 1.4) or
 * any answer of length zero. Reading `json()` of an empty body throws, and a
 * call the server did carry out would then look like a failure.
 */
async function bodyOf(response: Response): Promise<unknown> {
	if (response.status === 204 || response.status === 205) return undefined;
	const text = await response.text();
	if (text.trim() === '') return undefined;
	return JSON.parse(text);
}

/** The real client: `fetch` against the Go server. */
export function createHttpApi(
	fetchFn: typeof fetch = (input, init) => fetch(input, init),
	base: string = API_BASE
): Api {
	function request<T>(
		method: string,
		path: string,
		body?: unknown,
		headers: Record<string, string> = {},
		signal?: AbortSignal
	): Promise<T> {
		return retryAfterConfirm(() => send<T>(method, path, body, headers, signal), signal);
	}

	async function send<T>(
		method: string,
		path: string,
		body?: unknown,
		headers: Record<string, string> = {},
		signal?: AbortSignal
	): Promise<T> {
		let response: Response;
		try {
			response = await fetchFn(`${base}${path}`, {
				method,
				credentials: 'same-origin',
				headers: {
					Accept: 'application/json',
					...(body === undefined ? {} : { 'Content-Type': 'application/json' }),
					...headers
				},
				body: body === undefined ? undefined : JSON.stringify(body),
				signal
			});
		} catch {
			throw new ApiError(0, 'network', 'Could not reach the server');
		}
		if (!response.ok) {
			const error = await parseError(response, `${base}${path}`);
			if (error.code === 'password_change_required') passwordChangeRequired();
			if (
				method !== 'GET' &&
				error.status === 403 &&
				error.code === 'forbidden' &&
				error.details?.reason === 'cross_origin'
			)
				originRefused();
			throw error;
		}
		return (await bodyOf(response)) as T;
	}

	/** A call whose body is not JSON (a file, 1.3 "My data"): the response itself, replayed after a confirmation. */
	function raw(
		method: string,
		path: string,
		body: BodyInit | undefined,
		headers: Record<string, string>
	): Promise<Response> {
		return retryAfterConfirm(async () => {
			let response: Response;
			try {
				response = await fetchFn(`${base}${path}`, {
					method,
					credentials: 'same-origin',
					headers,
					body
				});
			} catch {
				throw new ApiError(0, 'network', 'Could not reach the server');
			}
			if (!response.ok) {
				const error = await parseError(response, `${base}${path}`);
				if (error.code === 'password_change_required') passwordChangeRequired();
				throw error;
			}
			return response;
		});
	}

	return {
		setupStatus: () => request('GET', '/setup/status'),
		verifySetupCode: (code) =>
			request('POST', '/setup/verify-code', undefined, { [SETUP_CODE_HEADER]: code }),
		setupMounts: (code) =>
			request('GET', '/setup/mounts', undefined, { [SETUP_CODE_HEADER]: code }),
		testStorage: (code, body) =>
			request('POST', '/setup/test-storage', body, { [SETUP_CODE_HEADER]: code }),
		setupCheckup: (code, body) =>
			request('POST', '/setup/checkup', body, { [SETUP_CODE_HEADER]: code }),
		adminCheckup: () => request('POST', '/admin/checkup'),
		adminAbout: () => request('GET', '/admin/about'),
		adminSettings: () => request('GET', '/admin/settings'),
		updateAdminSettings: (body) => request('PATCH', '/admin/settings', body),
		setBaseUrl: (body) => request('PUT', '/admin/base-url', body),
		adminStorage: () => request('GET', '/admin/storage'),
		saveS3Keys: (body) => request('PUT', '/admin/storage/s3/keys', body),
		resetVault: (body) => request('POST', '/admin/storage/vault/reset', body),
		storageMove: () => request('GET', '/admin/storage/move'),
		checkStorageMove: (body) => request('POST', '/admin/storage/move/check', body),
		startStorageMove: (body) => request('POST', '/admin/storage/move', body),
		pauseStorageMove: () => request('POST', '/admin/storage/move/pause', {}),
		resumeStorageMove: () => request('POST', '/admin/storage/move/resume', {}),
		retryStorageMove: () => request('POST', '/admin/storage/move/retry', {}),
		cancelStorageMove: () => request('POST', '/admin/storage/move/cancel', { confirm: true }),
		approveStorageMove: (problems) =>
			request('POST', '/admin/storage/move/approve', { problems }),
		storageMoveProblems: (cursor) =>
			request(
				'GET',
				cursor
					? `/admin/storage/move/problems?cursor=${encodeURIComponent(cursor)}`
					: '/admin/storage/move/problems'
			),
		filesCryptCheck: () => request('POST', '/admin/storage/encryption/check', {}),
		filesCryptKey: () => request('POST', '/admin/storage/encryption/key', {}),
		filesCryptStart: (body) => request('POST', '/admin/storage/encryption/start', body),
		filesCryptDisable: () =>
			request('POST', '/admin/storage/encryption/disable', { confirm: true }),
		filesCryptPause: () => request('POST', '/admin/storage/encryption/pause', {}),
		filesCryptResume: () => request('POST', '/admin/storage/encryption/resume', {}),
		filesCryptRetry: () => request('POST', '/admin/storage/encryption/retry', {}),
		filesCryptApprove: (problems) =>
			request('POST', '/admin/storage/encryption/approve', { problems }),
		filesCryptProblems: (cursor) =>
			request(
				'GET',
				cursor
					? `/admin/storage/encryption/problems?after=${encodeURIComponent(cursor)}`
					: '/admin/storage/encryption/problems'
			),
		eraseOldStorage: () => request('POST', '/admin/storage/old/erase', { confirm: true }),
		forgetOldStorage: () => request('POST', '/admin/storage/old/forget', { confirm: true }),
		remindOldStorageLater: () => request('POST', '/admin/storage/old/remind-later', {}),
		addMount: (body) => request('POST', '/admin/storage/mounts', body),
		updateMount: (id, body) => request('PATCH', `/admin/storage/mounts/${id}`, body),
		removeMount: (id, body) => request('DELETE', `/admin/storage/mounts/${id}`, body),
		rescanMount: (id, body) => request('POST', `/admin/storage/mounts/${id}/rescan`, body),
		setup: (code, body) => request('POST', '/setup', body, { [SETUP_CODE_HEADER]: code }),
		login: (body) => request('POST', '/auth/login', body),
		loginCode: (body) => request('POST', '/auth/login/2fa', body),
		twoFactorStatus: () => request('GET', '/auth/2fa'),
		twoFactorSetup: (password) => request('POST', '/auth/2fa/setup', { password }),
		twoFactorEnable: (code) => request('POST', '/auth/2fa/enable', { code }),
		twoFactorRecoveryCodes: (password, code) =>
			request('POST', '/auth/2fa/recovery-codes', { password, code }),
		twoFactorDisable: (password, code) =>
			request('POST', '/auth/2fa/disable', { password, code }),
		confirm: (body) => request('POST', '/auth/confirm', body),
		confirmSso: (body) => request('POST', '/auth/confirm/sso', body),
		logout: () => request('POST', '/auth/logout'),
		me: () => request('GET', '/auth/me'),
		listUsers: () => request('GET', '/admin/users'),
		createUser: (body) => request('POST', '/admin/users', body),
		updateUser: (id, body) => request('PATCH', `/admin/users/${id}`, body),
		deleteUser: (id) => request('DELETE', `/admin/users/${id}`),
		home: (recent) => request('GET', recent === undefined ? '/home' : `/home?recent=${recent}`),
		listSpaces: () => request('GET', '/spaces'),
		listRoot: (spaceId) => request('GET', `/spaces/${spaceId}/children`),
		getNode: (id) => request('GET', `/nodes/${encodeURIComponent(id)}`),
		listFolder: (id) => request('GET', `/nodes/${encodeURIComponent(id)}/children`),
		createFolder: (body) => request('POST', '/nodes', body),
		updateNode: (id, body) => request('PATCH', `/nodes/${encodeURIComponent(id)}`, body),
		copyNodes: (body) => request('POST', '/nodes/copy', body),
		trashNode: (id) => request('DELETE', `/nodes/${encodeURIComponent(id)}`),
		listTrash: () => request('GET', '/trash'),
		restoreNode: (id) => request('POST', `/nodes/${encodeURIComponent(id)}/restore`),
		deleteForever: (id) => request('DELETE', `/trash/${encodeURIComponent(id)}`),
		emptyTrash: () => request('DELETE', '/trash'),
		downloadUrl: (id) => `${base}/nodes/${encodeURIComponent(id)}/download`,
		prepareZip: (ids) => request('POST', '/zip', { ids }),
		zipUrl: (token) => `${base}/zip/${encodeURIComponent(token)}`,
		thumbnailUrl: (id, size) =>
			`${base}/nodes/${encodeURIComponent(id)}/thumbnail?size=${size}`,
		contentUrl: (id, as) =>
			`${base}/nodes/${encodeURIComponent(id)}/content${as ? `?as=${as}` : ''}`,
		relatedUrl: (id, path) =>
			`${base}/nodes/${encodeURIComponent(id)}/related${query({ path })}`,
		historyChildren: (spaceId, folderId, at) =>
			request(
				'GET',
				`/addons/history/${folderId === null ? `spaces/${spaceId}` : `nodes/${encodeURIComponent(folderId)}`}/children${query({ at })}`
			),
		historyVersions: (id) =>
			request('GET', `/addons/history/nodes/${encodeURIComponent(id)}/versions`),
		historyVersionUrl: (id, versionId, download) =>
			`${base}/addons/history/nodes/${encodeURIComponent(id)}/versions/${encodeURIComponent(versionId)}/${download ? 'download' : 'content'}`,
		historyActivity: (spaceId, options = {}) =>
			request('GET', `/addons/history/spaces/${spaceId}/activity${query({ ...options })}`),
		restoreVersion: (id, versionId) =>
			request(
				'POST',
				`/addons/history/nodes/${encodeURIComponent(id)}/versions/${encodeURIComponent(versionId)}/restore`
			),
		restoreToDate: (body) => request('POST', '/addons/history/restore', body),
		historyCount: (nodeIds) => request('POST', '/addons/history/count', { nodeIds }),
		historyCountTrash: () => request('POST', '/addons/history/count', { trash: true }),
		historyUsage: () => request('GET', '/addons/history/usage'),
		adminAddons: () => request('GET', '/admin/addons'),
		addonImpact: (id) => request('GET', `/admin/addons/${encodeURIComponent(id)}/impact`),
		addonSettings: (id) => request('GET', `/admin/addons/${encodeURIComponent(id)}/settings`),
		saveAddonSettings: (id, settings) =>
			request('PUT', `/admin/addons/${encodeURIComponent(id)}/settings`, settings),
		applyAddons: (body) => request('POST', '/admin/addons/apply', body),
		addonAccess: (id) => request('GET', `/admin/addons/${encodeURIComponent(id)}/access`),
		saveAddonAccess: (id, body) =>
			request('PUT', `/admin/addons/${encodeURIComponent(id)}/access`, body),
		previewAddonAccess: (id, body) =>
			request(
				'GET',
				`/admin/addons/${encodeURIComponent(id)}/access/preview?${accessQuery(body)}`
			),
		userAddons: (userId) => request('GET', `/admin/users/${userId}/addons`),
		userShares: (userId) => request('GET', `/admin/users/${userId}/shares`),
		search: (q, { signal, ...options } = {}) =>
			request('GET', `/search${query({ q, ...options })}`, undefined, {}, signal),
		listFavorites: () => request('GET', '/favorites'),
		listTasks: (since) => request('GET', since ? `/tasks?since=${since}` : '/tasks'),
		cancelTask: (id) => request('POST', `/tasks/${id}/cancel`),
		retryTask: (id) => request('POST', `/tasks/${id}/retry`),
		addFavorite: (nodeId) => request('PUT', `/favorites/${encodeURIComponent(nodeId)}`),
		removeFavorite: (nodeId) => request('DELETE', `/favorites/${encodeURIComponent(nodeId)}`),
		listRecent: (options = {}) => request('GET', `/recent${query(options)}`),
		nodeLinks: (id) => request('GET', `/nodes/${encodeURIComponent(id)}/links`),
		listArchive: (id) => request('GET', `/nodes/${encodeURIComponent(id)}/archive`),
		storageReport: (options = {}) => request('GET', `/storage/report${query(options)}`),
		storageFolder: (id) => request('GET', `/storage/folders/${encodeURIComponent(id)}`),
		storageDuplicates: (options = {}) => request('GET', `/storage/duplicates${query(options)}`),
		saveHomeLayout: (body) => request('PUT', '/home/layout', body),
		createLink: (body) => request('POST', '/links', body),
		listLinks: (options = {}) => request('GET', `/links${query(options)}`),
		updateLink: (id, body) => request('PATCH', `/links/${id}`, body),
		disableLink: (id) => request('POST', `/links/${id}/disable`),
		linkUrl: (id) => request('GET', `/links/${id}/url`),
		linkReceived: (id, cursor) => request('GET', `/links/${id}/received${query({ cursor })}`),
		adminListLinks: (options = {}) => request('GET', `/admin/links${query(options)}`),
		adminDisableLink: (id) => request('POST', `/admin/links/${id}/disable`),
		publicLink: (token) => request('GET', publicPath(token)),
		publicLinkPassword: (token, password) =>
			request('POST', `${publicPath(token)}/password`, { password }),
		publicChildren: (token, folder) =>
			request('GET', `${publicPath(token)}/children${query({ folder })}`),
		publicDownloadUrl: (token, node) =>
			`${base}${publicPath(token)}/download${query({ node })}`,
		publicZipUrl: (token, folder) => `${base}${publicPath(token)}/zip${query({ folder })}`,
		publicThumbnailUrl: (token, node, size) =>
			`${base}${publicPath(token)}/thumbnail${query({ node, size })}`,
		publicContentUrl: (token, node, as) =>
			`${base}${publicPath(token)}/content${query({ node, as })}`,
		publicRelatedUrl: (token, node, path) =>
			`${base}${publicPath(token)}/related${query({ node, path })}`,
		publicUploadEndpoint: (token) => `${base}${publicPath(token)}/upload`,
		// v0.6: each issue writes its calls in its own file (teams/index.ts).
		teams: createHttpTeams((method, path, body) => request(method, path, body)),
		// v0.7 (#306): the directory and single sign-on.
		directory: createHttpDirectory((method, path, body) => request(method, path, body)),
		// 1.3 (#8, #22): the section "My data" of My account (account/data/client.ts).
		myData: createHttpMyData({
			base,
			request: (method, path, body) => request(method, path, body),
			raw
		}),
		// 1.4 (#23): the backup of the whole server (serverbackup/client.ts).
		serverBackup: createHttpServerBackup({
			base,
			request: (method, path, body, headers) => request(method, path, body, headers),
			confirmNow
		})
	};
}

/** The public routes of a share or drop link (types.ts, v0.5). */
function publicPath(token: string): string {
	return `/public/${encodeURIComponent(token)}`;
}

/** A query string ("?q=fac&limit=20") from the parameters that are set; "" when none is. */
export function query(params: Record<string, string | number | undefined>): string {
	const search = new URLSearchParams();
	for (const [key, value] of Object.entries(params)) {
		if (value !== undefined) search.set(key, String(value));
	}
	const text = search.toString();
	return text ? `?${text}` : '';
}

/** The query of GET /admin/addons/{id}/access/preview: everyone, then each account and group. */
function accessQuery(rule: AddonAccessRequest): string {
	const params = new URLSearchParams({ everyone: String(rule.everyone) });
	for (const id of rule.users) params.append('user', String(id));
	for (const id of rule.groups) params.append('group', String(id));
	return params.toString();
}
