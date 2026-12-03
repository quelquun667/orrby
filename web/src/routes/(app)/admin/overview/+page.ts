import { adminTabGuard } from '#lib/admin/tabs.ts';

// Administration > Overview (#278): not found while its tab is hidden.
export function load() {
	adminTabGuard('overview');
}
