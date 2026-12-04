import { adminTabGuard } from '#lib/admin/tabs.ts';

// Administration > Backup (1.4, #23): not found while its tab is hidden.
export function load() {
	adminTabGuard('backup');
}
