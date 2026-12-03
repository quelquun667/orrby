import { flushSync, mount, unmount, type Component } from 'svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { api, ApiError } from '#lib/api/index.ts';
import { session } from '#lib/auth/session.svelte.ts';
import type { User } from '#lib/api/types.ts';
import TwoFactorStep from '#lib/components/auth/TwoFactorStep.svelte';
import * as m from '#lib/paraglide/messages.js';
import Host from './TwoFactorDialogHost.test-host.svelte';
import type { TwoFactorMode } from './TwoFactorDialog.svelte';

/*
 * Two-step sign-in in the browser: the account dialogs (keyboard and focus
 * checklist, each step, each refusal) and the code step of the sign-in.
 */

let mounted: object[] = [];

afterEach(() => {
	for (const component of mounted) void unmount(component);
	mounted = [];
	document.body.innerHTML = '';
	vi.restoreAllMocks();
});

async function settle() {
	for (let i = 0; i < 6; i++) {
		await Promise.resolve();
		flushSync();
		await new Promise((resolve) => setTimeout(resolve, 10));
	}
}

function key(target: EventTarget, name: string) {
	target.dispatchEvent(
		new KeyboardEvent('keydown', { key: name, bubbles: true, cancelable: true })
	);
}

const openDialog = () => document.querySelector<HTMLElement>('[role="dialog"][data-state="open"]');
const tabbables = (root: HTMLElement) =>
	[...root.querySelectorAll<HTMLElement>('button, input, a[href], [tabindex]')].filter(
		(node) => !node.hasAttribute('disabled') && node.getAttribute('tabindex') !== '-1'
	);

function type(id: string, value: string) {
	const input = document.getElementById(id) as HTMLInputElement;
	input.value = value;
	input.dispatchEvent(new Event('input', { bubbles: true }));
	flushSync();
}

async function submit() {
	const form = openDialog()!.querySelector('form')!;
	form.dispatchEvent(new SubmitEvent('submit', { bubbles: true, cancelable: true }));
	await settle();
}

async function open(mode: TwoFactorMode, ondone = vi.fn()) {
	mounted.push(
		mount(Host as Component<{ mode: TwoFactorMode; ondone?: () => void }>, {
			target: document.body,
			props: { mode, ondone }
		})
	);
	const opener = document.getElementById('opener') as HTMLButtonElement;
	opener.focus();
	opener.click();
	await settle();
	return opener;
}

const codes = Array.from({ length: 10 }, (_, i) => `AAAA-BBBB-CC${String(i).padStart(2, '2')}`);

describe.each(['setup', 'codes', 'disable'] as const)('the %s dialog', (mode) => {
	it('puts the focus on the password field when it opens', async () => {
		await open(mode);
		expect(openDialog()).not.toBeNull();
		expect(document.activeElement).toBe(document.getElementById('twofa-password'));
	});

	it('keeps Tab inside', async () => {
		const opener = await open(mode);
		const dialog = openDialog()!;
		const controls = tabbables(dialog);
		expect(controls.length).toBeGreaterThan(1);
		controls.at(-1)!.focus();
		key(controls.at(-1)!, 'Tab');
		await settle();
		expect(dialog.contains(document.activeElement)).toBe(true);
		opener.focus();
		await settle();
		expect(dialog.contains(document.activeElement)).toBe(true);
	});

	it('submits on Enter: the first submit button of the form is not Cancel', async () => {
		await open(mode);
		const form = openDialog()!.querySelector('form')!;
		const first = form.querySelector<HTMLButtonElement>('button[type="submit"]');
		expect(first?.textContent).not.toContain(m.action_cancel());
		const cancel = [...form.querySelectorAll('button')].find((b) =>
			b.textContent?.includes(m.action_cancel())
		);
		expect(cancel?.type).toBe('button');
	});

	it('closes on Escape and gives the focus back to its button', async () => {
		const opener = await open(mode);
		key(document.activeElement!, 'Escape');
		await settle();
		expect(openDialog()).toBeNull();
		expect(document.activeElement).toBe(opener);
	});
});

describe('turning it on', () => {
	it('goes from the password to the QR code to the recovery codes', async () => {
		const setup = vi.spyOn(api, 'twoFactorSetup').mockResolvedValue({
			secret: 'JBSWY3DPEHPK3PXPJBSWY3DPEHPK3PXP',
			uri: 'otpauth://totp/Orrby:alex?secret=JBSW',
			qr: 'data:image/svg+xml;base64,PHN2Zy8+'
		});
		const enable = vi.spyOn(api, 'twoFactorEnable').mockResolvedValue({ recoveryCodes: codes });
		const ondone = vi.fn();
		await open('setup', ondone);
		type('twofa-password', 'pass-word-1');
		await submit();
		expect(setup).toHaveBeenCalledWith('pass-word-1');
		const dialog = openDialog()!;
		expect(dialog.querySelector('img')?.getAttribute('alt')).toBe(m.twofa_qr_alt());
		expect(dialog.textContent).toContain('JBSW Y3DP EHPK 3PXP');
		// Focus moves to the code field.
		expect(document.activeElement).toBe(document.getElementById('twofa-code'));
		// The key wraps between its groups of four, never inside one.
		expect(dialog.querySelector('code')?.className).not.toContain('break-all');
		// Only the code itself is monospace, not its label or its hint.
		const codeField = document.getElementById('twofa-code')!;
		expect(codeField.className).toContain('font-mono');
		expect(codeField.closest('div.flex')?.className).not.toContain('font-mono');
		expect(
			dialog.querySelector('label[for="twofa-code"]')?.closest('div.flex')?.className
		).not.toContain('font-mono');
		type('twofa-code', '123456');
		await submit();
		expect(enable).toHaveBeenCalledWith('123456');
		expect(ondone).toHaveBeenCalledOnce();
		const items = [...openDialog()!.querySelectorAll('li')].map((li) => li.textContent);
		expect(items).toEqual(codes);
		// The secret is gone from the screen.
		expect(openDialog()!.textContent).not.toContain('JBSW');
		expect(openDialog()!.contains(document.activeElement)).toBe(true);
	});

	it('says when the password is wrong, and stays on it', async () => {
		vi.spyOn(api, 'twoFactorSetup').mockRejectedValue(
			new ApiError(403, 'wrong_password', 'wrong')
		);
		await open('setup');
		type('twofa-password', 'nope');
		await submit();
		expect(openDialog()!.querySelector('[role="alert"]')?.textContent?.trim()).toBe(
			m.twofa_error_password()
		);
		expect(document.activeElement).toBe(document.getElementById('twofa-password'));
	});

	it('closes and sends back to the sign-in when the session was closed (401)', async () => {
		vi.spyOn(api, 'twoFactorSetup').mockRejectedValue(
			new ApiError(401, 'unauthenticated', 'closed')
		);
		const expire = vi.spyOn(session, 'expire');
		await open('setup');
		type('twofa-password', 'nope');
		await submit();
		expect(expire).toHaveBeenCalledTimes(1);
		expect(openDialog()).toBeNull();
	});

	it('says when the first code is wrong', async () => {
		vi.spyOn(api, 'twoFactorSetup').mockResolvedValue({ secret: 'AB', uri: 'x', qr: 'data:,' });
		vi.spyOn(api, 'twoFactorEnable').mockRejectedValue(new ApiError(403, 'invalid_code', 'x'));
		await open('setup');
		type('twofa-password', 'pass-word-1');
		await submit();
		type('twofa-code', '000000');
		await submit();
		expect(openDialog()!.querySelector('[role="alert"]')?.textContent?.trim()).toBe(
			m.twofa_error_code()
		);
		expect(document.activeElement).toBe(document.getElementById('twofa-code'));
	});
});

describe('the recovery codes are shown once', () => {
	async function toCodes() {
		vi.spyOn(api, 'twoFactorRecoveryCodes').mockResolvedValue({ recoveryCodes: codes });
		const opener = await open('codes');
		type('twofa-password', 'pass-word-1');
		type('twofa-code', '123456');
		await submit();
		expect(openDialog()!.querySelectorAll('li')).toHaveLength(10);
		return opener;
	}

	it('has no X, and neither Escape nor a click outside closes it', async () => {
		await toCodes();
		expect(openDialog()!.querySelector('[data-slot="dialog-close"]')).toBeNull();
		key(document.activeElement!, 'Escape');
		await settle();
		expect(openDialog()).not.toBeNull();
		for (const type of ['pointerdown', 'pointerup', 'click']) {
			document.body.dispatchEvent(
				new PointerEvent(type, { bubbles: true, cancelable: true, pointerType: 'mouse' })
			);
		}
		await settle();
		expect(openDialog()).not.toBeNull();
		expect(openDialog()!.querySelectorAll('li')).toHaveLength(10);
	});

	it('closes only with the button that says they were kept', async () => {
		const opener = await toCodes();
		const done = [...openDialog()!.querySelectorAll<HTMLButtonElement>('button')].find(
			(button) => button.textContent?.trim() === m.twofa_codes_done()
		)!;
		done.click();
		await settle();
		expect(openDialog()).toBeNull();
		expect(document.activeElement).toBe(opener);
	});

	it('does not close on Escape while the turning on is in flight', async () => {
		vi.spyOn(api, 'twoFactorSetup').mockResolvedValue({ secret: 'AB', uri: 'x', qr: 'data:,' });
		let release: (value: { recoveryCodes: string[] }) => void = () => {};
		vi.spyOn(api, 'twoFactorEnable').mockReturnValue(
			new Promise((resolve) => {
				release = resolve;
			})
		);
		await open('setup');
		type('twofa-password', 'pass-word-1');
		await submit();
		type('twofa-code', '123456');
		await submit();
		key(document.activeElement!, 'Escape');
		await settle();
		expect(openDialog()).not.toBeNull();
		release({ recoveryCodes: codes });
		await settle();
		expect(openDialog()!.querySelectorAll('li')).toHaveLength(10);
	});
});

describe('new codes and turning it off', () => {
	it('needs the password and a code to make new codes, and sends both', async () => {
		const make = vi
			.spyOn(api, 'twoFactorRecoveryCodes')
			.mockResolvedValue({ recoveryCodes: codes });
		await open('codes');
		type('twofa-password', 'pass-word-1');
		const button = openDialog()!.querySelector<HTMLButtonElement>('button[type="submit"]')!;
		expect(button.disabled).toBe(true);
		type('twofa-code', ' aaaa-bbbb-cccc ');
		expect(button.disabled).toBe(false);
		await submit();
		expect(make).toHaveBeenCalledWith('pass-word-1', 'aaaa-bbbb-cccc');
	});

	it('says when the code is wrong, and stays on the code', async () => {
		vi.spyOn(api, 'twoFactorRecoveryCodes').mockRejectedValue(
			new ApiError(403, 'invalid_code', 'x')
		);
		await open('codes');
		type('twofa-password', 'pass-word-1');
		type('twofa-code', '000000');
		await submit();
		expect(openDialog()!.querySelector('[role="alert"]')?.textContent?.trim()).toBe(
			m.twofa_error_code()
		);
		expect(document.activeElement).toBe(document.getElementById('twofa-code'));
	});

	it('shows 10 new codes after the password', async () => {
		vi.spyOn(api, 'twoFactorRecoveryCodes').mockResolvedValue({ recoveryCodes: codes });
		await open('codes');
		type('twofa-password', 'pass-word-1');
		type('twofa-code', '123456');
		await submit();
		expect(openDialog()!.querySelectorAll('li')).toHaveLength(10);
	});

	it('needs the password and a code to turn off, then closes', async () => {
		const disable = vi.spyOn(api, 'twoFactorDisable').mockResolvedValue();
		const ondone = vi.fn();
		const opener = await open('disable', ondone);
		type('twofa-password', 'pass-word-1');
		// Not without the code.
		const button = openDialog()!.querySelector<HTMLButtonElement>('button[type="submit"]')!;
		expect(button.disabled).toBe(true);
		type('twofa-code', 'aaaa-bbbb-cccc');
		await submit();
		expect(disable).toHaveBeenCalledWith('pass-word-1', 'aaaa-bbbb-cccc');
		expect(ondone).toHaveBeenCalledOnce();
		expect(openDialog()).toBeNull();
		expect(document.activeElement).toBe(opener);
	});
});

describe('the code step of the sign-in', () => {
	function step() {
		const onsignedin = vi.fn();
		const onback = vi.fn();
		mounted.push(
			mount(TwoFactorStep, {
				target: document.body,
				props: { token: 't', onsignedin, onback }
			})
		);
		flushSync();
		return { onsignedin, onback };
	}
	const field = () => document.getElementById('login-code') as HTMLInputElement;
	async function send(code: string) {
		type('login-code', code);
		document
			.querySelector('form')!
			.dispatchEvent(new SubmitEvent('submit', { bubbles: true, cancelable: true }));
		await settle();
	}

	it('starts on the code field and signs in with a right code', async () => {
		const user = { id: 2, username: 'alex' } as User;
		const loginCode = vi.spyOn(api, 'loginCode').mockResolvedValue({ user });
		const { onsignedin } = step();
		expect(document.activeElement).toBe(field());
		await send(' 123456 ');
		expect(loginCode).toHaveBeenCalledWith({ token: 't', code: '123456' });
		expect(onsignedin).toHaveBeenCalledWith(user);
	});

	it('says how many attempts are left, then goes back to the password', async () => {
		const spy = vi
			.spyOn(api, 'loginCode')
			.mockRejectedValueOnce(new ApiError(403, 'invalid_code', 'x', { attemptsLeft: 2 }))
			.mockRejectedValueOnce(new ApiError(403, 'invalid_code', 'x', { attemptsLeft: 0 }));
		const { onback } = step();
		await send('000000');
		expect(document.querySelector('[role="alert"]')?.textContent?.trim()).toBe(
			m.login_code_error({ count: 2 })
		);
		expect(document.activeElement).toBe(field());
		expect(field().value).toBe('');
		await send('000000');
		expect(spy).toHaveBeenCalledTimes(2);
		expect(onback).toHaveBeenCalledWith(true);
	});

	it('goes back to the password when the sign-in expired', async () => {
		vi.spyOn(api, 'loginCode').mockRejectedValue(new ApiError(401, 'challenge_expired', 'x'));
		const { onback } = step();
		await send('123456');
		expect(onback).toHaveBeenCalledWith(true);
	});

	it('asks for a recovery code when app codes cannot be checked', async () => {
		vi.spyOn(api, 'loginCode').mockRejectedValue(new ApiError(503, 'code_unavailable', 'x'));
		step();
		await send('123456');
		expect(document.querySelector('[role="alert"]')?.textContent?.trim()).toBe(
			m.twofa_error_unavailable()
		);
	});
});
