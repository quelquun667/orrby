import { flushSync, mount, unmount } from 'svelte';
import { afterEach, beforeEach, describe, expect, it } from 'vitest';
import { SUDO_KEY } from '#lib/admin/updates.ts';
import CodeStep from './CodeStep.svelte';

/*
 * The setup code step shows the commands that find the code, with the same
 * "Show sudo in the commands" box as the update steps (same key in the
 * browser): unticked, the command that reads the service's logs has no sudo.
 */
let instance: object | null = null;

function open() {
	instance = mount(CodeStep, {
		target: document.body,
		props: { code: '', error: null, problem: null, touch: () => {}, edit: () => {} }
	});
	flushSync();
}

const lines = () => [...document.querySelectorAll('ul code')].map((c) => c.textContent?.trim());
const sudoBox = () => document.querySelector<HTMLInputElement>('[data-sudo-toggle] input')!;

beforeEach(() => localStorage.clear());

afterEach(() => {
	if (instance) void unmount(instance);
	instance = null;
	document.body.innerHTML = '';
	localStorage.clear();
});

describe('the setup code step, the sudo box', () => {
	it('shows sudo at first, with the box ticked', () => {
		open();
		expect(sudoBox().checked).toBe(true);
		expect(lines()).toEqual([
			'docker logs orrby 2>&1 | grep setup_code | tail -n 1',
			'sudo journalctl -u orrby | grep setup_code | tail -n 1'
		]);
	});

	it('unticked, takes sudo out and keeps the choice', () => {
		open();
		sudoBox().click();
		flushSync();
		expect(lines()[1]).toBe('journalctl -u orrby | grep setup_code | tail -n 1');
		expect(localStorage.getItem(SUDO_KEY)).toBe('false');
	});

	it('starts from the kept box, the one of the update steps too', () => {
		localStorage.setItem(SUDO_KEY, 'false');
		open();
		expect(sudoBox().checked).toBe(false);
		expect(lines()[1]).toBe('journalctl -u orrby | grep setup_code | tail -n 1');
	});

	it('takes an unreadable kept value as ticked', () => {
		localStorage.setItem(SUDO_KEY, 'maybe');
		open();
		expect(sudoBox().checked).toBe(true);
		expect(lines()[1]).toBe('sudo journalctl -u orrby | grep setup_code | tail -n 1');
	});
});
