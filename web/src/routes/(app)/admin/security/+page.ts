import { adminTabGuard } from '#lib/admin/tabs.ts';

// Administration > Security (#275 and #276): not found while its tab is hidden.
export function load() {
	adminTabGuard('security');
}
