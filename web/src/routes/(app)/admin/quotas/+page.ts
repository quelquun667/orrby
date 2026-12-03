import { adminTabGuard } from '#lib/admin/tabs.ts';

// Administration > Quotas and filtering (#274): not found while its tab is hidden.
export function load() {
	adminTabGuard('quotas');
}
