import { flushSync, mount, unmount } from 'svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';
import ServerZoneSelect from './ServerZoneSelect.svelte';

/*
 * The field of the server time zone (1.15, #168, review): Enter picks only
 * what was aimed at or typed, and the arrows keep the option in sight.
 */
const choices = [
	{ value: 'machine', label: 'Like the machine', search: 'Like the machine' },
	{ value: 'America/New_York', label: 'America/New_York' },
	{ value: 'Europe/Paris', label: 'Europe/Paris' }
];

let instance: object | null = null;
const onchoose = vi.fn();

function mountField(value = 'Europe/Paris') {
	instance = mount(ServerZoneSelect, {
		target: document.body,
		props: { id: 'zone', label: 'Zone', choices, value, onchoose }
	});
	return document.querySelector<HTMLInputElement>('#zone')!;
}

function key(input: HTMLInputElement, name: string) {
	input.dispatchEvent(
		new KeyboardEvent('keydown', { key: name, bubbles: true, cancelable: true })
	);
	flushSync();
}

afterEach(() => {
	if (instance) void unmount(instance);
	instance = null;
	document.body.innerHTML = '';
	onchoose.mockReset();
	vi.restoreAllMocks();
});

describe('Enter in the field', () => {
	it('after a click, with nothing aimed at or typed, changes nothing', () => {
		const input = mountField();
		input.click();
		flushSync();
		expect(document.querySelector('[data-zone-list]')).not.toBeNull();
		key(input, 'Enter');
		expect(input.value).toBe('Europe/Paris');
		expect(onchoose).not.toHaveBeenCalled();
	});

	it('picks the option aimed at with the arrows', () => {
		const input = mountField();
		input.click();
		flushSync();
		key(input, 'ArrowDown');
		key(input, 'ArrowDown');
		key(input, 'Enter');
		expect(input.value).toBe('America/New_York');
		expect(onchoose).toHaveBeenCalledWith('America/New_York');
	});

	it('picks the first match of what was typed', () => {
		const input = mountField('machine');
		input.value = 'new york';
		input.dispatchEvent(new Event('input', { bubbles: true }));
		flushSync();
		key(input, 'Enter');
		expect(input.value).toBe('America/New_York');
	});
});

describe('the option aimed at', () => {
	it('is scrolled into view, the nearest way', () => {
		// jsdom does not scroll: the call is what counts.
		const scroll = vi.fn();
		Element.prototype.scrollIntoView = scroll;
		const input = mountField();
		input.click();
		flushSync();
		key(input, 'ArrowDown');
		expect(scroll).toHaveBeenCalledWith({ block: 'nearest' });
		expect(scroll.mock.contexts.at(-1)).toBe(document.getElementById('zone-option-0'));
		delete (Element.prototype as { scrollIntoView?: unknown }).scrollIntoView;
	});
});
