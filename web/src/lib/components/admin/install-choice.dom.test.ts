import { flushSync, mount, unmount } from 'svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { SUDO_KEY } from '#lib/admin/updates.ts';
import type { AdminUpdates } from '#lib/api/types.ts';
import * as m from '#lib/paraglide/messages.js';
import UpdatesSection from './UpdatesSection.svelte';

/*
 * Administration > About, "Updates": the choice between the Docker steps
 * and the binary steps (a group of radio buttons that starts on the
 * installation detected), and the "Show sudo in the commands" box that
 * takes `sudo` out of the commands shown and copied, kept by the browser.
 */
let mounted: object[] = [];

const available: AdminUpdates = {
	enabled: true,
	checking: false,
	state: 'available',
	current: '1.1.0',
	latest: '1.2.0',
	releaseUrl: 'https://github.com/quelquun667/orrby/releases/tag/v1.2.0',
	checkedAt: '2026-12-04T08:00:00Z',
	attemptAt: '2026-12-04T08:00:00Z',
	error: '',
	errorStatus: 0,
	install: 'docker',
	arch: 'amd64'
};

function section(updates: AdminUpdates) {
	mounted.push(
		mount(UpdatesSection, { target: document.body, props: { updates, onexpired: vi.fn() } })
	);
	flushSync();
}

function reload(updates: AdminUpdates) {
	void unmount(mounted.pop()!);
	document.body.innerHTML = '';
	section(updates);
}

const radio = (kind: string) =>
	document.querySelector<HTMLButtonElement>(`[role="radio"][data-install="${kind}"]`)!;
const commands = (kind: string) =>
	[...document.querySelectorAll(`[data-steps="${kind}"] pre`)].map((pre) => pre.textContent);
const sudoBox = () => document.querySelector<HTMLInputElement>('[data-sudo-toggle] input')!;
const copyOf = (id: string) =>
	document.querySelector<HTMLButtonElement>(`[data-command="${id}"] button`)!;
const press = (el: Element, key: string) => {
	el.dispatchEvent(new KeyboardEvent('keydown', { key, bubbles: true, cancelable: true }));
	flushSync();
};

beforeEach(() => {
	localStorage.clear();
	Object.defineProperty(navigator, 'clipboard', {
		value: { writeText: vi.fn().mockResolvedValue(undefined) },
		configurable: true
	});
});

afterEach(() => {
	for (const component of mounted) void unmount(component);
	mounted = [];
	document.body.innerHTML = '';
	localStorage.clear();
	vi.restoreAllMocks();
});

describe('the choice of installation', () => {
	it('starts on a Docker installation, marks it as detected and shows only its steps', () => {
		section(available);
		expect(radio('docker').getAttribute('aria-checked')).toBe('true');
		expect(radio('binary').getAttribute('aria-checked')).toBe('false');
		expect(radio('docker').querySelector('[data-detected]')).not.toBeNull();
		expect(radio('binary').querySelector('[data-detected]')).toBeNull();
		expect(radio('docker').textContent).toContain(m.updates_install_docker());
		expect(radio('binary').textContent).toContain(m.updates_install_binary());
		expect(commands('docker')).toHaveLength(3);
		expect(document.querySelector('[data-steps="binary"]')).toBeNull();
	});

	it('starts on a binary installation, marks it as detected and shows only its steps', () => {
		section({ ...available, install: 'binary' });
		expect(radio('binary').getAttribute('aria-checked')).toBe('true');
		expect(radio('docker').getAttribute('aria-checked')).toBe('false');
		expect(radio('binary').querySelector('[data-detected]')).not.toBeNull();
		expect(radio('docker').querySelector('[data-detected]')).toBeNull();
		expect(commands('binary')).toHaveLength(2);
		expect(document.querySelector('[data-steps="docker"]')).toBeNull();
	});

	it('is a named group of radio buttons with one keyboard stop', () => {
		section(available);
		const group = document.querySelector('[role="radiogroup"]')!;
		expect(group.getAttribute('aria-label')).toBe(m.updates_install_choice());
		expect(radio('docker').getAttribute('tabindex')).toBe('0');
		expect(radio('binary').getAttribute('tabindex')).toBe('-1');
	});

	it('changes with the arrows, moving the focus and showing the other steps', async () => {
		section(available);
		radio('docker').focus();
		press(radio('docker'), 'ArrowRight');
		await vi.waitFor(() => expect(document.activeElement).toBe(radio('binary')));
		expect(radio('binary').getAttribute('aria-checked')).toBe('true');
		expect(radio('docker').getAttribute('aria-checked')).toBe('false');
		expect(document.querySelector('[data-steps="docker"]')).toBeNull();
		expect(commands('binary')).toHaveLength(2);
		expect(radio('binary').getAttribute('tabindex')).toBe('0');
		press(radio('binary'), 'ArrowLeft');
		expect(radio('docker').getAttribute('aria-checked')).toBe('true');
		expect(commands('docker')).toHaveLength(3);
		press(radio('docker'), 'End');
		expect(radio('binary').getAttribute('aria-checked')).toBe('true');
		press(radio('binary'), 'Home');
		expect(radio('docker').getAttribute('aria-checked')).toBe('true');
	});

	it('changes with a click too', () => {
		section(available);
		radio('binary').click();
		flushSync();
		expect(radio('binary').getAttribute('aria-checked')).toBe('true');
		expect(commands('binary')).toHaveLength(2);
	});
});

describe('the sudo box', () => {
	it('is under the steps, ticked at first, with the commands as the docs write them', () => {
		section({ ...available, install: 'binary' });
		expect(sudoBox().checked).toBe(true);
		expect(sudoBox().closest('label')!.textContent).toContain(m.commands_sudo_show());
		expect(commands('binary')[1]).toContain('sudo systemctl stop orrby');
	});

	it('unticked, takes sudo out of the commands shown and of the commands copied', async () => {
		section({ ...available, install: 'binary' });
		sudoBox().click();
		flushSync();
		expect(sudoBox().checked).toBe(false);
		const install = commands('binary')[1]!;
		expect(install).not.toContain('sudo');
		expect(install).toContain(
			'systemctl stop orrby\ncp /usr/local/bin/orrby /usr/local/bin/orrby.old'
		);
		copyOf('binary-install').click();
		await vi.waitFor(() => expect(navigator.clipboard.writeText).toHaveBeenCalled());
		const copied = vi.mocked(navigator.clipboard.writeText).mock.calls[0][0];
		expect(copied).not.toContain('sudo');
		expect(copied).toContain('install -m 0755 orrby /usr/local/bin/orrby');
		// Ticked again: the commands are back.
		sudoBox().click();
		flushSync();
		expect(commands('binary')[1]).toContain('sudo systemctl stop orrby');
	});

	it('keeps the box in the browser, and the next page starts from it', () => {
		section({ ...available, install: 'binary' });
		sudoBox().click();
		flushSync();
		expect(localStorage.getItem(SUDO_KEY)).toBe('false');
		reload({ ...available, install: 'binary' });
		expect(sudoBox().checked).toBe(false);
		expect(commands('binary')[1]).not.toContain('sudo');
		sudoBox().click();
		flushSync();
		expect(localStorage.getItem(SUDO_KEY)).toBe('true');
	});

	it('takes an unreadable kept value as ticked', () => {
		localStorage.setItem(SUDO_KEY, '{not a box');
		section({ ...available, install: 'binary' });
		expect(sudoBox().checked).toBe(true);
		expect(commands('binary')[1]).toContain('sudo systemctl stop orrby');
	});
});
