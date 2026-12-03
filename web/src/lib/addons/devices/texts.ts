import {
	addon_devices_err_disk_full,
	addon_devices_err_gone,
	addon_devices_err_other,
	addon_devices_err_quota,
	addon_devices_err_stalled,
	addon_devices_expired,
	addon_devices_expires_hours,
	addon_devices_expires_minutes,
	addon_devices_expires_soon,
	addon_devices_name_browser,
	addon_devices_name_on,
	addon_devices_sent,
	addon_devices_state_declined,
	addon_devices_state_downloaded,
	addon_devices_state_expired,
	addon_devices_state_saved,
	addon_devices_state_waiting,
	err_network
} from '#lib/paraglide/messages.js';
import { expiryOf, type Fate, type NameWords, type Refusal } from './rules.ts';

/** The expiry of a send, said plainly ("Deleted in 23 h if not taken"). */
export function expiryText(expiresAt: string, now: number): string {
	const expiry = expiryOf(expiresAt, now);
	switch (expiry.kind) {
		case 'hours':
			return addon_devices_expires_hours({ hours: expiry.hours });
		case 'minutes':
			return addon_devices_expires_minutes({ minutes: expiry.minutes });
		case 'soon':
			return addon_devices_expires_soon();
		default:
			return addon_devices_expired();
	}
}

/** What became of a file this device sent. */
export function fateText(fate: Exclude<Fate, 'cancelled'>, device: string): string {
	switch (fate) {
		case 'downloaded':
			return addon_devices_state_downloaded({ device });
		case 'saved':
			return addon_devices_state_saved({ device });
		case 'declined':
			return addon_devices_state_declined({ device });
		case 'expired':
			return addon_devices_state_expired();
		default:
			return addon_devices_state_waiting({ device });
	}
}

/**
 * What the toast says once a file is on its way to `device`: "Sent" for a device that is online (it shows
 * the file at once), and "Waiting for ..." for one that is not: nothing has reached it yet.
 */
export function sentText(device: { name: string; online: boolean }): string {
	return device.online
		? addon_devices_sent({ device: device.name })
		: addon_devices_state_waiting({ device: device.name });
}

/** Why a file could not be sent. */
export function refusalText(name: string, refusal: Refusal | null): string {
	switch (refusal) {
		case 'quota':
			return addon_devices_err_quota({ name });
		case 'disk_full':
			return addon_devices_err_disk_full({ name });
		case 'gone':
			return addon_devices_err_gone({ name });
		case 'stalled':
			return addon_devices_err_stalled({ name });
		case 'network':
			return err_network();
		default:
			return addon_devices_err_other({ name });
	}
}

/** The words of a guessed device name, in the language of the interface now. */
export function nameWords(): NameWords {
	return {
		on: (browser, system) => addon_devices_name_on({ browser, system }),
		browser: addon_devices_name_browser()
	};
}
