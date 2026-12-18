import { flushSync, mount, unmount } from 'svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { api } from '#lib/api/index.ts';
import * as m from '#lib/paraglide/messages.js';
import { button, click, settle } from '../move/move-fixtures.ts';
import { enc, pass } from './crypt-fixtures.ts';
import CryptProgress from './CryptProgress.svelte';
import Host from './CryptProgressHost.test-host.svelte';

/*
 * The pass in progress: the bar and the words, a read of the storage every 2
 * seconds while it moves and none while it is paused, and the buttons of each
 * state (a pause for problems has its two ways out, B-B4).
 */
let mounted: object[] = [];
const handlers = () => ({
	onupdate: vi.fn(),
	onpause: vi.fn(),
	onresume: vi.fn(),
	onretry: vi.fn(),
	ondisable: vi.fn(),
	onapprove: vi.fn(),
	onagain: vi.fn()
});

function show(encryption = pass(), over: Record<string, unknown> = {}) {
	const props = { encryption, ...handlers(), ...over };
	mounted.push(mount(CryptProgress, { target: document.body, props }));
	flushSync();
	return props;
}

beforeEach(() => {
	vi.spyOn(api, 'adminStorage').mockResolvedValue({ encryption: pass() } as never);
	vi.spyOn(api, 'filesCryptProblems').mockResolvedValue({ problems: [], next: '' });
	Object.defineProperty(document, 'visibilityState', { value: 'visible', configurable: true });
});
afterEach(() => {
	for (const component of mounted) void unmount(component);
	mounted = [];
	document.body.innerHTML = '';
	vi.useRealTimers();
	vi.restoreAllMocks();
});

const text = () => document.body.textContent ?? '';
const testid = (id: string) => document.querySelector(`[data-testid="${id}"]`);

describe('the words', () => {
	it('says the state, the files and data done and the time left', () => {
		show();
		expect(testid('crypt-state')?.textContent).toBe(m.crypt_state_encrypting());
		expect(testid('crypt-progress-text')?.textContent).toMatch(
			/27 % · 12,400 \/ 48,213 files, .* \/ .*, about 18m/
		);
	});

	it('says a decryption as such, and drops the time when the server has none', () => {
		show(pass({ state: 'decrypting', etaSeconds: undefined }));
		expect(testid('crypt-state')?.textContent).toBe(m.crypt_state_decrypting());
		expect(testid('crypt-progress-text')?.textContent).not.toContain('about');
	});

	it('says it waits for a backup, which is not a pause', () => {
		show(pass({ waitingForBackup: true }));
		expect(testid('crypt-waiting-backup')?.textContent).toBe(m.crypt_waiting_backup());
		expect(button(m.crypt_pause())).toBeDefined();
	});

	it('says a pause the administrator asked for plainly, and other pauses as an alert', () => {
		show(pass({ paused: true, reason: 'admin' }));
		expect(testid('crypt-paused-by-admin')?.textContent).toBe(m.crypt_reason_admin());
		expect(testid('crypt-pause-reason')).toBeNull();
	});

	it.each([
		['service_down', m.crypt_reason_service_down()],
		['key_locked', m.crypt_reason_key_locked()]
	] as const)('says the pause %s in an alert', (reason, sentence) => {
		show(pass({ paused: true, reason }));
		expect(testid('crypt-pause-reason')?.textContent).toContain(sentence);
		expect(button(m.crypt_resume())).toBeDefined();
	});
});

describe('the read every 2 seconds', () => {
	it('reads the storage again every 2 seconds while the pass moves, not before', async () => {
		vi.useFakeTimers();
		const props = show();
		await vi.advanceTimersByTimeAsync(1999);
		expect(api.adminStorage).not.toHaveBeenCalled();
		await vi.advanceTimersByTimeAsync(1);
		expect(api.adminStorage).toHaveBeenCalledTimes(1);
		await vi.advanceTimersByTimeAsync(2000);
		expect(api.adminStorage).toHaveBeenCalledTimes(2);
		expect(props.onupdate).toHaveBeenCalledWith(
			expect.objectContaining({ state: 'encrypting' })
		);
	});

	it('does not read a paused pass', async () => {
		vi.useFakeTimers();
		show(pass({ paused: true, reason: 'admin' }));
		await vi.advanceTimersByTimeAsync(10_000);
		expect(api.adminStorage).not.toHaveBeenCalled();
	});

	it('does not read while the page is hidden', async () => {
		vi.useFakeTimers();
		Object.defineProperty(document, 'visibilityState', { value: 'hidden', configurable: true });
		show();
		await vi.advanceTimersByTimeAsync(6000);
		expect(api.adminStorage).not.toHaveBeenCalled();
	});

	it('stops reading when the pass is paused while the screen stays', async () => {
		vi.useFakeTimers();
		mounted.push(
			mount(Host, {
				target: document.body,
				props: { start: pass(), paused: pass({ paused: true, reason: 'admin' }) }
			})
		);
		flushSync();
		await vi.advanceTimersByTimeAsync(2000);
		expect(api.adminStorage).toHaveBeenCalledTimes(1);
		click(document.querySelector('[data-testid="flip"]'));
		await vi.advanceTimersByTimeAsync(10_000);
		expect(api.adminStorage).toHaveBeenCalledTimes(1);
	});
});

describe('the buttons', () => {
	it('has Pause while it moves, and calls it', () => {
		const props = show();
		click(button(m.crypt_pause()));
		expect(props.onpause).toHaveBeenCalledOnce();
		expect(button(m.crypt_resume())).toBeUndefined();
	});

	it('has Resume when paused by the administrator', () => {
		const props = show(pass({ paused: true, reason: 'admin' }));
		click(button(m.crypt_resume()));
		expect(props.onresume).toHaveBeenCalledOnce();
		expect(button(m.crypt_pause())).toBeUndefined();
	});

	it('has Try again and Turn off in a pause for problems of an encryption (B-B4)', async () => {
		const props = show(
			pass({ paused: true, reason: 'problems', problems: 3, blockingProblems: 2 })
		);
		await settle();
		expect(testid('crypt-pause-reason')?.textContent).toContain('3 files could not be handled');
		expect(button(m.crypt_resume())).toBeUndefined();
		click(button(m.crypt_retry()));
		expect(props.onretry).toHaveBeenCalledOnce();
		click(button(m.crypt_disable()));
		expect(props.ondisable).toHaveBeenCalledOnce();
		expect(button(m.crypt_approve())).toBeUndefined();
		expect(button(m.crypt_enable_again())).toBeUndefined();
	});

	it('has Turn off anyway and Encrypt again in a pause for problems of a decryption (B-B4)', async () => {
		const props = show(
			pass({
				state: 'decrypting',
				paused: true,
				reason: 'problems',
				problems: 2,
				blockingProblems: 0
			})
		);
		await settle();
		expect(testid('crypt-approve-text')?.textContent).toBe(m.crypt_approve_text({ count: 2 }));
		click(button(m.crypt_approve()));
		expect(props.onapprove).toHaveBeenCalledWith(2);
		click(button(m.crypt_enable_again()));
		expect(props.onagain).toHaveBeenCalledOnce();
		expect(button(m.crypt_resume())).toBeUndefined();
		expect(button(m.crypt_retry())).toBeUndefined();
	});

	it('offers Try again, not Turn off anyway, while a decryption has blocking problems', async () => {
		show(
			pass({
				state: 'decrypting',
				paused: true,
				reason: 'problems',
				problems: 2,
				blockingProblems: 1
			})
		);
		await settle();
		expect(button(m.crypt_retry())).toBeDefined();
		expect(button(m.crypt_approve())).toBeUndefined();
	});

	it('lists the files it could not handle', async () => {
		vi.mocked(api.filesCryptProblems).mockResolvedValue({
			problems: [
				{ key: 'a/b', kind: 'mismatch', nodeName: 'Scan facture 2024.pdf' },
				{ key: 'c/d', kind: 'damaged', thumbOf: 'IMG_2231.jpg' }
			],
			next: ''
		});
		show(pass({ paused: true, reason: 'problems', problems: 2, blockingProblems: 1 }));
		await settle();
		expect(text()).toContain('Scan facture 2024.pdf');
		expect(text()).toContain(m.crypt_problem_mismatch());
		expect(text()).toContain(m.crypt_problem_thumbnail_of({ name: 'IMG_2231.jpg' }));
		expect(text()).toContain(m.crypt_problem_damaged());
	});

	it('disables its buttons while an action runs', () => {
		show(pass(), { busy: true });
		expect(button(m.crypt_pause())?.disabled).toBe(true);
	});

	it('has no button for a state with nothing to do', () => {
		show(enc({ state: 'encrypting', paused: false, objectsTotal: 1, bytesTotal: 1 }));
		expect(document.querySelectorAll('button')).toHaveLength(1);
	});
});
