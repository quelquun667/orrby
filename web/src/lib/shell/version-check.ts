import { version } from '$app/env';

/** Written by SvelteKit in every build; Orrby serves the app at the root, like the API. */
export const VERSION_FILE = '/_app/version.json';

/**
 * Asks the server which build it serves. True: the same build as this tab,
 * so parts that failed to load failed for another reason (the server was
 * restarting, the Wi-Fi dropped). False: another build, the tab is out of
 * date. Null: no usable answer, nothing can be said.
 */
export async function serverRunsThisVersion(
	fetcher: typeof fetch = fetch,
	own: string = version
): Promise<boolean | null> {
	try {
		const response = await fetcher(VERSION_FILE, { cache: 'no-store' });
		if (!response.ok) return null;
		const data: unknown = await response.json();
		if (typeof data !== 'object' || data === null || !('version' in data)) return null;
		const served = data.version;
		if (typeof served !== 'string' || served === '') return null;
		return served === own;
	} catch {
		return null;
	}
}
