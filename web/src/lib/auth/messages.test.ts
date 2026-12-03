import { describe, expect, it } from 'vitest';
import { ApiError } from '#lib/api/client.ts';
import * as m from '#lib/paraglide/messages.js';
import { adminErrorMessage, fieldMessage } from './messages.ts';

describe('adminErrorMessage', () => {
	it('has its own text for self_action and last_admin', () => {
		const self = new ApiError(409, 'self_action', '');
		const last = new ApiError(409, 'last_admin', '');
		expect(adminErrorMessage(self)).toBe(m.admin_error_self());
		expect(adminErrorMessage(last)).toBe(m.admin_error_last_admin());
		expect(m.admin_error_last_admin()).not.toBe(m.admin_error_self());
	});

	it('has its own text for a deletion under way (#329)', () => {
		const running = new ApiError(409, 'user_deletion_running', '');
		expect(adminErrorMessage(running)).toBe(m.admin_error_deletion_running());
		expect(m.admin_error_deletion_running()).not.toBe(m.err_generic());
	});

	it('uses the network text, and the generic one for everything else', () => {
		expect(adminErrorMessage(new ApiError(0, 'network', ''))).toBe(m.err_network());
		for (const code of ['bad_request', 'not_implemented', 'method_not_allowed', 'internal']) {
			const error = new ApiError(500, code as 'internal', '');
			expect(adminErrorMessage(error)).toBe(m.err_generic());
		}
		expect(adminErrorMessage(new Error('boom'))).toBe(m.err_generic());
	});
});

describe('fieldMessage', () => {
	it('has its own texts for the setup code', () => {
		expect(fieldMessage('code', 'required')).toBe(m.err_setup_code_required());
		expect(fieldMessage('code', 'invalid')).toBe(m.err_setup_code_invalid());
		expect(m.err_setup_code_required()).not.toBe(m.err_required());
	});
});
