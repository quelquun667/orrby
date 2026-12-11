import type { AdminUpdates, MeUpdate } from './types.ts';

/*
 * The check for a new version in the mock (dev:mock, `&update=`): the
 * running build is 1.1.0 and 1.2.0 is out. `docker`, `podman` and `binary` choose the
 * installation, `off` starts with the switch off, `error` keeps a failed
 * last try, `current` runs 1.2.0 already. Without the option the demo runs
 * a dev build and shows no notice.
 */

export type UpdateDemo = 'docker' | 'podman' | 'binary' | 'off' | 'error' | 'current';

export interface MockUpdates {
	/** The switch; absent: on, unless the demo is `off`. */
	enabled?: boolean;
	/** Reads of GET /admin/about left that say "checking" after the switch is turned back on. */
	checkingReads?: number;
}

const CHECKED_AT = '2026-12-04T08:00:00Z';
const FAILED_AT = '2026-12-04T09:30:00Z';

export function updateCheckOn(
	state: MockUpdates | undefined,
	demo: UpdateDemo | undefined
): boolean {
	return state?.enabled ?? demo !== 'off';
}

function running(demo: UpdateDemo | undefined): string {
	if (!demo) return '0.1.0-dev';
	return demo === 'current' ? '1.2.0' : '1.1.0';
}

/** GET /admin/about `updates`; a read while checking counts down. */
export function mockAboutUpdates(state: MockUpdates, demo: UpdateDemo | undefined): AdminUpdates {
	const enabled = updateCheckOn(state, demo);
	const current = running(demo);
	const base: AdminUpdates = {
		enabled,
		checking: false,
		state: 'off',
		current,
		latest: '',
		releaseUrl: '',
		checkedAt: null,
		attemptAt: null,
		error: '',
		errorStatus: 0,
		install: demo === 'binary' || demo === 'podman' ? demo : 'docker',
		arch: 'amd64'
	};
	if (!enabled) return base;
	const checking = (state.checkingReads ?? 0) > 0;
	if (checking) state.checkingReads = (state.checkingReads ?? 0) - 1;
	const failed = demo === 'error';
	return {
		...base,
		checking,
		state: !demo ? 'unreleased_build' : demo === 'current' ? 'up_to_date' : 'available',
		latest: '1.2.0',
		releaseUrl: 'https://github.com/quelquun667/orrby/releases/tag/v1.2.0',
		checkedAt: CHECKED_AT,
		attemptAt: failed ? FAILED_AT : CHECKED_AT,
		error: failed ? 'status' : '',
		errorStatus: failed ? 503 : 0
	};
}

/** GET /auth/me `update` for an administrator. */
export function mockMeUpdate(
	state: MockUpdates | undefined,
	demo: UpdateDemo | undefined
): MeUpdate | undefined {
	if (!demo || demo === 'current' || !updateCheckOn(state, demo)) return undefined;
	return { current: running(demo), latest: '1.2.0' };
}

/** Saves the switch; turned back on, the next two reads say "checking". */
export function setUpdateCheck(
	state: MockUpdates,
	demo: UpdateDemo | undefined,
	on: boolean
): void {
	if (on && !updateCheckOn(state, demo)) state.checkingReads = 2;
	state.enabled = on;
}
