import { adminTabGuard } from '#lib/admin/tabs.ts';

// Administration > Journal (#277): not found while its tab is hidden.
export function load() {
	adminTabGuard('journal');
}
