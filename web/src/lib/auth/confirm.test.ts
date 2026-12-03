import { describe, expect, it } from 'vitest';
import { ApiError } from '#lib/api/client.ts';
import type { ConfirmReturn } from '#lib/api/types.ts';
import * as m from '#lib/paraglide/messages.js';
import { returnPath, takeConfirmReturn } from './confirm.ts';
import { confirmBackMessage, confirmFailure } from './confirm-texts.ts';

describe('the return from the provider', () => {
	it('reads the value and gives the address without it, the rest kept', () => {
		const url = new URL('http://localhost/admin/users?tab=new&confirm=ok#top');
		expect(takeConfirmReturn(url)).toEqual({ value: 'ok', clean: '/admin/users?tab=new#top' });
		expect(takeConfirmReturn(new URL('http://localhost/a?confirm=identity'))).toEqual({
			value: 'identity',
			clean: '/a'
		});
	});

	it('does nothing without the parameter', () => {
		expect(takeConfirmReturn(new URL('http://localhost/a?x=1#h'))).toEqual({
			value: null,
			clean: '/a?x=1#h'
		});
	});

	it('comes back to the page it left, without an old answer or a fragment', () => {
		expect(returnPath(new URL('http://localhost/admin/users?tab=new&confirm=failed#x'))).toBe(
			'/admin/users?tab=new'
		);
		expect(returnPath(new URL('http://localhost/account'))).toBe('/account');
	});

	it('has a message for every value of the contract, ok apart from the failures', () => {
		const values: ConfirmReturn[] = [
			'ok',
			'identity',
			'session',
			'disabled',
			'password',
			'refused',
			'stale_login',
			'failed',
			'unavailable'
		];
		const texts = values.map((value) => confirmBackMessage(value).text);
		expect(new Set(texts).size).toBe(values.length);
		expect(confirmBackMessage('ok')).toEqual({ ok: true, text: m.confirm_back_ok() });
		for (const value of values.slice(1)) expect(confirmBackMessage(value).ok).toBe(false);
	});

	it('reads a value it does not know as a failure, never as a success', () => {
		expect(confirmBackMessage('hello')).toEqual({ ok: false, text: m.confirm_back_failed() });
		// An inherited name is not a value either.
		expect(confirmBackMessage('toString')).toEqual({
			ok: false,
			text: m.confirm_back_failed()
		});
	});
});

describe('the errors of the window', () => {
	const failure = (code: ApiError['code'], status = 403, retryAfter?: number) =>
		confirmFailure(new ApiError(status, code, 'x', { retryAfter }));

	it('puts the wrong password and the wrong code back on their field', () => {
		expect(failure('wrong_password')).toEqual({
			kind: 'message',
			text: m.confirm_err_password(),
			field: 'password'
		});
		expect(failure('invalid_code')).toEqual({
			kind: 'message',
			text: m.confirm_err_code(),
			field: 'code'
		});
	});

	it('tells the wait of a 429, or says a few minutes without it', () => {
		expect(failure('rate_limited', 429, 42)).toMatchObject({
			text: m.confirm_err_rate({ seconds: 42 })
		});
		expect(failure('rate_limited', 429)).toMatchObject({ text: m.confirm_err_rate_unknown() });
	});

	it('says what is unavailable', () => {
		expect(failure('busy', 503)).toMatchObject({ text: m.confirm_err_busy() });
		expect(failure('directory_unavailable', 503)).toMatchObject({
			text: m.confirm_err_directory()
		});
		expect(failure('code_unavailable', 503)).toMatchObject({
			text: m.confirm_err_code_unavailable()
		});
		expect(failure('network', 0)).toMatchObject({ text: m.err_network() });
	});

	it('sends a closed session back to the sign-in', () => {
		expect(failure('unauthenticated', 401)).toEqual({ kind: 'session' });
	});

	it('switches to the other way when the account confirms differently', () => {
		expect(failure('confirm_by_sso')).toEqual({ kind: 'switch', method: 'sso' });
		expect(failure('confirm_by_password')).toEqual({ kind: 'switch', method: 'password' });
	});

	it('reads anything else as the generic message', () => {
		expect(confirmFailure(new Error('boom'))).toMatchObject({ text: m.err_generic() });
		expect(failure('internal', 500)).toMatchObject({ text: m.err_generic() });
	});
});
