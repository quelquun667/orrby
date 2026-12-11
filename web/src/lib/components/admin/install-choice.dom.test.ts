import { flushSync, mount, unmount } from 'svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { AdminUpdates } from '#lib/api/types.ts';
import * as m from '#lib/paraglide/messages.js';
import UpdatesSection from './UpdatesSection.svelte';

/*
 * Administration > About, "Updates": the choice between the Docker, Podman
 * and binary steps (a group of radio buttons that starts on the
 * installation detected, whichever it is).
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

const radio = (kind: string) =>
	document.querySelector<HTMLButtonElement>(`[role="radio"][data-install="${kind}"]`)!;
const commands = (kind: string) =>
	[...document.querySelectorAll(`[data-steps="${kind}"] pre`)].map((pre) => pre.textContent);
const press = (el: Element, key: string) => {
	el.dispatchEvent(new KeyboardEvent('keydown', { key, bubbles: true, cancelable: true }));
	flushSync();
};

beforeEach(() => {
	Object.defineProperty(navigator, 'clipboard', {
		value: { writeText: vi.fn().mockResolvedValue(undefined) },
		configurable: true
	});
});

afterEach(() => {
	for (const component of mounted) void unmount(component);
	mounted = [];
	document.body.innerHTML = '';
	vi.restoreAllMocks();
});

const STEPS = { docker: 3, podman: 3, binary: 2 } as const;
const KINDS = ['docker', 'podman', 'binary'] as const;

describe('the choice of installation', () => {
	for (const kind of KINDS) {
		it(`starts on a ${kind} installation, marks it as detected and shows only its steps`, () => {
			section({ ...available, install: kind });
			for (const other of KINDS) {
				expect(radio(other).getAttribute('aria-checked')).toBe(String(other === kind));
				expect(radio(other).querySelector('[data-detected]') !== null).toBe(other === kind);
				expect(document.querySelector(`[data-steps="${other}"]`) !== null).toBe(
					other === kind
				);
			}
			expect(commands(kind)).toHaveLength(STEPS[kind]);
		});
	}

	it('names the three buttons, and gives the Podman commands', () => {
		section({ ...available, install: 'podman' });
		expect(radio('docker').textContent).toContain(m.updates_install_docker());
		expect(radio('podman').textContent).toContain(m.updates_install_podman());
		expect(radio('binary').textContent).toContain(m.updates_install_binary());
		expect(commands('podman')).toEqual([
			'export ORRBY_IMAGE_TAG=1.2.0',
			'podman compose pull\npodman compose up -d',
			"podman logs orrby | grep 'database ready'"
		]);
	});

	it('is a named group of radio buttons with one keyboard stop', () => {
		section(available);
		const group = document.querySelector('[role="radiogroup"]')!;
		expect(group.getAttribute('aria-label')).toBe(m.updates_install_choice());
		expect(radio('docker').getAttribute('tabindex')).toBe('0');
		expect(radio('podman').getAttribute('tabindex')).toBe('-1');
		expect(radio('binary').getAttribute('tabindex')).toBe('-1');
	});

	it('keeps the group reachable by Tab when the value is unknown', () => {
		section({ ...available, install: 'k8s' as AdminUpdates['install'] });
		expect(radio('docker').getAttribute('tabindex')).toBe('0');
		expect(radio('podman').getAttribute('tabindex')).toBe('-1');
		expect(radio('binary').getAttribute('tabindex')).toBe('-1');
	});

	it('names the block of steps it controls and marks the chosen one with a check', () => {
		section({ ...available, install: 'podman' });
		const id = document.querySelector('[role="radiogroup"]')!.getAttribute('aria-controls');
		expect(id).toBeTruthy();
		expect(document.getElementById(id!)).toBe(document.querySelector('[data-steps="podman"]'));
		for (const kind of KINDS) {
			expect(radio(kind).querySelector('[data-checked]') !== null).toBe(kind === 'podman');
		}
	});

	it('changes with the arrows, moving the focus and showing the other steps', async () => {
		section(available);
		radio('docker').focus();
		press(radio('docker'), 'ArrowRight');
		await vi.waitFor(() => expect(document.activeElement).toBe(radio('podman')));
		expect(radio('podman').getAttribute('aria-checked')).toBe('true');
		expect(radio('docker').getAttribute('aria-checked')).toBe('false');
		expect(document.querySelector('[data-steps="docker"]')).toBeNull();
		expect(commands('podman')).toHaveLength(3);
		expect(radio('podman').getAttribute('tabindex')).toBe('0');
		press(radio('podman'), 'ArrowRight');
		expect(radio('binary').getAttribute('aria-checked')).toBe('true');
		expect(commands('binary')).toHaveLength(2);
		// The ends meet: after the last is the first, before the first is the last.
		press(radio('binary'), 'ArrowRight');
		expect(radio('docker').getAttribute('aria-checked')).toBe('true');
		press(radio('docker'), 'ArrowLeft');
		expect(radio('binary').getAttribute('aria-checked')).toBe('true');
		press(radio('binary'), 'ArrowUp');
		expect(radio('podman').getAttribute('aria-checked')).toBe('true');
		press(radio('podman'), 'End');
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
