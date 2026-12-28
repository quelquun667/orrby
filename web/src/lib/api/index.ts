import { createHttpApi } from './client.ts';
import { createMockApi } from './mock.ts';
import { CRYPT_DEMOS, type CryptDemo } from './mock-crypt.ts';
import { ENTRA_DEMOS, type EntraDemo } from './mock-entra.ts';
import type { MoveDemo } from './mock-storage.ts';
import type { Api } from './types.ts';

/** True under `npm run dev:mock`: the UI runs on the in-memory API. */
export const MOCK_API = import.meta.env.VITE_ORRBY_MOCK_API === '1';

/** The API the app talks to: the mock in `dev:mock`, the Go server otherwise. */
export const api: Api = MOCK_API
	? createMockApi({
			preset: presetFromUrl(),
			// `&mockMoveFrom=s3` opens a demo that already runs on S3 (a move then goes to the local disk).
			demoStorage:
				demoStorageFromUrl() ??
				(new URLSearchParams(globalThis.location?.search).get('mockMoveFrom') === 's3'
					? 's3'
					: undefined),
			demoMounts: new URLSearchParams(globalThis.location?.search).get('mounts') === 'demo',
			demoAddons: demoAddonsFromUrl(),
			demoConfirm: demoConfirmFromUrl(),
			// Old files and duplicates for the Storage page; `&cleanup=none` leaves them out.
			demoCleanup: new URLSearchParams(globalThis.location?.search).get('cleanup') !== 'none',
			demoUpdate: demoUpdateFromUrl(),
			demoAddress: demoAddressFromUrl(),
			demoBackup: demoBackupFromUrl(),
			demoZone: demoZoneFromUrl(),
			demoRestore: demoRestoreFromUrl(),
			demoMove: demoMoveFromUrl(),
			demoCrypt: demoCryptFromUrl(),
			demoEntra: demoEntraFromUrl(),
			demoAccess: new URLSearchParams(globalThis.location?.search).get('mock') === 'access'
		})
	: createHttpApi();

/** `?mock=ready` or `?mock=login` opens a screen with setup already done (dev:mock only). */
function presetFromUrl(): 'ready' | 'login' | undefined {
	const value = new URLSearchParams(globalThis.location?.search).get('mock');
	// `?mock=access` (1.7.0): a ready server where Notes has a chosen rule.
	if (value === 'access') return 'ready';
	return value === 'ready' || value === 'login' ? value : undefined;
}

/** `&backup=set`, `failed`, `running`, `samedisk`, `offsite`, `offsitefailed` or `offsitepaused`: the server backup page (dev:mock only). */
function demoBackupFromUrl():
	| 'set'
	| 'failed'
	| 'running'
	| 'samedisk'
	| 'offsite'
	| 'offsitefailed'
	| 'offsitepaused'
	| undefined {
	const value = new URLSearchParams(globalThis.location?.search).get('backup');
	return value === 'set' ||
		value === 'failed' ||
		value === 'running' ||
		value === 'samedisk' ||
		value === 'offsite' ||
		value === 'offsitefailed' ||
		value === 'offsitepaused'
		? value
		: undefined;
}

/** `&mockZone=utc`, `docker` or `binary`: the server's time zone and its machine (dev:mock only). */
function demoZoneFromUrl(): 'utc' | 'docker' | 'binary' | undefined {
	const value = new URLSearchParams(globalThis.location?.search).get('mockZone');
	return value === 'utc' || value === 'docker' || value === 'binary' ? value : undefined;
}

/** `&restore=empty`, `running`, `failed`, `done` or `s3stopped`: the restore at setup (dev:mock only). */
function demoRestoreFromUrl():
	'empty' | 'running' | 'failed' | 'done' | 's3stopped' | 'storage_unreachable' | undefined {
	const value = new URLSearchParams(globalThis.location?.search).get('restore');
	return value === 'empty' ||
		value === 'running' ||
		value === 'failed' ||
		value === 'done' ||
		value === 's3stopped' ||
		value === 'storage_unreachable'
		? value
		: undefined;
}

/** `&update=docker`, `podman`, `binary`, `off`, `error` or `current`: the check for a new version (dev:mock only). */
function demoUpdateFromUrl():
	'docker' | 'podman' | 'binary' | 'off' | 'error' | 'current' | undefined {
	const value = new URLSearchParams(globalThis.location?.search).get('update');
	return value === 'docker' ||
		value === 'podman' ||
		value === 'binary' ||
		value === 'off' ||
		value === 'error' ||
		value === 'current'
		? value
		: undefined;
}

/** `&address=env` or `other`: Orrby's address set by ORRBY_BASE_URL, or saved and not the page's (dev:mock only). */
function demoAddressFromUrl(): 'env' | 'other' | undefined {
	const value = new URLSearchParams(globalThis.location?.search).get('address');
	return value === 'env' || value === 'other' ? value : undefined;
}

/** `&demo-confirm=password`, `code` or `sso`: sensitive actions ask a confirmation first (dev:mock only). */
function demoConfirmFromUrl(): 'password' | 'code' | 'sso' | undefined {
	const value = new URLSearchParams(globalThis.location?.search).get('demo-confirm');
	return value === 'password' || value === 'code' || value === 'sso' ? value : undefined;
}

/** `&mockMove=none`, `copying`, `paused_outage`, `awaiting_approval`, `failed`, `switched`, `remind` or `old_deleting`: Administration > Storage in each state of a storage move (dev:mock only). */
function demoMoveFromUrl(): MoveDemo | undefined {
	const value = new URLSearchParams(globalThis.location?.search).get('mockMove');
	return value === 'none' ||
		value === 'copying' ||
		value === 'paused_outage' ||
		value === 'awaiting_approval' ||
		value === 'failed' ||
		value === 'switched' ||
		value === 'remind' ||
		value === 'old_deleting'
		? value
		: undefined;
}

/** `&mockCrypt=off`, `warnings`, `prepared`, `encrypting`, `paused_outage`, `paused_problems`, `on`, `decrypting`, `decrypt_problems`, `old_storage` or `old_encrypted` (with `&storage=s3`): the encryption of the files in each state (dev:mock only). */
function demoCryptFromUrl(): CryptDemo | undefined {
	const value = new URLSearchParams(globalThis.location?.search).get('mockCrypt');
	return CRYPT_DEMOS.find((demo) => demo === value);
}

/** `&mockEntra=empty`, `ready`, `first`, `running`, `throttled`, `soon`, `expired` or `onedirectory`: the Entra ID screens in each state (dev:mock only). */
function demoEntraFromUrl(): EntraDemo | undefined {
	const value = new URLSearchParams(globalThis.location?.search).get('mockEntra');
	return ENTRA_DEMOS.find((demo) => demo === value);
}

/** `&storage=s3`, `s3-locked` or `s3-down` sets the demo up on S3 (dev:mock only). */
function demoStorageFromUrl(): 'local' | 's3' | 's3-locked' | 's3-down' | undefined {
	const value = new URLSearchParams(globalThis.location?.search).get('storage');
	return value === 's3' || value === 's3-locked' || value === 's3-down' ? value : undefined;
}

/** `&addons=error`, `busy` or `fail` makes a component fail, `devices` adds the Devices component, `all` lists the 13 components (dev:mock only). */
function demoAddonsFromUrl():
	| 'error'
	| 'busy'
	| 'fail'
	| 'devices'
	| 'directory'
	| 'ntfsimport'
	| 'checking'
	| 'unneeded'
	| 'all'
	| undefined {
	const value = new URLSearchParams(globalThis.location?.search).get('addons');
	return value === 'error' ||
		value === 'busy' ||
		value === 'fail' ||
		value === 'devices' ||
		value === 'directory' ||
		value === 'ntfsimport' ||
		value === 'checking' ||
		value === 'unneeded' ||
		value === 'all'
		? value
		: undefined;
}

export {
	ApiError,
	isCancelled,
	onAddonNotFound,
	onConfirmRequired,
	onOriginRefused,
	onPasswordChangeRequired,
	retryAfterConfirm
} from './client.ts';
export type * from './types.ts';
