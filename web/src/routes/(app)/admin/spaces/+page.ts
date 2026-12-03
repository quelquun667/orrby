import { adminTabGuard } from '#lib/admin/tabs.ts';

// Administration > Team spaces (#272): not found while its tab is hidden.
export function load() {
	adminTabGuard('spaces');
}
