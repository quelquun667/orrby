import { describe, expect, it } from 'vitest';
import * as m from '#lib/paraglide/messages.js';
import { refusalOf } from './rules.ts';
import { refusalText, sentText } from './texts.ts';
import { ApiError } from '#lib/api/client.ts';

describe('refusalText', () => {
	it('says that a send cut for want of bytes stopped, and may be sent again', () => {
		const refusal = refusalOf(new ApiError(408, 'devices_upload_stalled', ''));
		expect(refusalText('a.txt', refusal)).toBe(m.addon_devices_err_stalled({ name: 'a.txt' }));
		expect(refusalText('a.txt', refusal)).not.toBe(refusalText('a.txt', 'other'));
	});
});

describe('sentText', () => {
	it('says Sent for a device that is online and that the file waits for when it is offline', () => {
		expect(sentText({ name: 'Phone', online: true })).toBe(
			m.addon_devices_sent({ device: 'Phone' })
		);
		expect(sentText({ name: 'Laptop', online: false })).toBe(
			m.addon_devices_state_waiting({ device: 'Laptop' })
		);
	});
});
