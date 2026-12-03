import { adminTabGuard } from '#lib/admin/tabs.ts';

// Administration > Groups (#272): not found while its tab is hidden.
export function load() {
	adminTabGuard('groups');
}
