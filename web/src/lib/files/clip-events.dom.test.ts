import { afterEach, describe, expect, it, vi } from 'vitest';
import { flushSync } from 'svelte';
import { cleanUp, entry, openFolder } from '#lib/components/app/menu-test-kit.ts';
import { clipboard } from './clipboard.svelte.ts';
import { clipHost } from './clip-host.ts';
import { files } from './explorer.svelte.ts';

const sendFiles = vi.hoisted(() => vi.fn(() => Promise.resolve()));
vi.mock('./actions-gate.ts', async (original) => ({
	...(await original<typeof import('./actions-gate.ts')>()),
	sendFiles
}));

/*
 * The app layout listens to the keys and to the browser's copy, cut and paste
 * events, and hands them to the explorer's clipboard through clip-host.ts
 * (#98): the clipboard's code comes with the explorer, not with the first
 * screen. What the layout used to do itself is done here, the same way.
 */

// The explorer's page imports it for its side effect: it registers as it loads.
await import('./clip-events.ts');
const events = () => clipHost.events!;

afterEach(() => {
	cleanUp();
	sendFiles.mockClear();
});

function pick(id: string): void {
	files.select(id);
	flushSync();
}

/** A copy or cut event as the browser fires it, with the clipboard data it carries. */
function clipboardEvent(type: 'copy' | 'cut' | 'paste', items: unknown[] = [], text = '') {
	const event = new Event(type, { bubbles: true, cancelable: true }) as ClipboardEvent;
	const data: Record<string, string> = text ? { 'text/plain': text } : {};
	Object.defineProperty(event, 'clipboardData', {
		value: {
			items,
			files: [],
			setData: (kind: string, value: string) => (data[kind] = value),
			getData: (kind: string) => data[kind] ?? ''
		}
	});
	return { event, data };
}

describe('the door the layout calls', () => {
	it('is open once the module has loaded', () => {
		expect(clipHost.events).not.toBeNull();
	});
});

describe('Ctrl+C and Ctrl+X', () => {
	it('hold the item the keys act on', () => {
		openFolder([entry('a', 'a.txt'), entry('b', 'b.txt')]);
		pick('b');
		events().copyKey();
		expect(clipboard.mode).toBe('copy');
		expect(clipboard.items.map((item) => item.id)).toEqual(['b']);
		events().cutKey();
		expect(clipboard.mode).toBe('cut');
		expect(clipboard.items.map((item) => item.id)).toEqual(['b']);
	});

	it('copy nothing where reading is not given (a drop folder)', () => {
		openFolder([entry('a', 'a.txt')], 'drop');
		pick('a');
		events().copyKey();
		expect(clipboard.isEmpty).toBe(true);
	});

	it('hold nothing when nothing is picked', () => {
		openFolder([entry('a', 'a.txt')]);
		events().copyKey();
		events().cutKey();
		expect(clipboard.isEmpty).toBe(true);
	});
});

describe("the browser's copy and cut events", () => {
	it('hold the item and write its name with the event', () => {
		openFolder([entry('a', 'a.txt')]);
		pick('a');
		const { event, data } = clipboardEvent('copy');
		events().clipboardOut(event, false);
		expect(clipboard.items.map((item) => item.id)).toEqual(['a']);
		expect(data['text/plain']).toBe('a.txt');
		expect(event.defaultPrevented).toBe(true);
	});

	it('leave the event to the browser when nothing is picked', () => {
		openFolder([entry('a', 'a.txt')]);
		const { event, data } = clipboardEvent('copy');
		events().clipboardOut(event, false);
		expect(event.defaultPrevented).toBe(false);
		expect(data['text/plain']).toBeUndefined();
	});

	it('do not cut in a folder that cannot change, nor copy without reading', () => {
		openFolder([entry('a', 'a.txt')], 'read');
		pick('a');
		const cut = clipboardEvent('cut');
		events().clipboardOut(cut.event, true);
		expect(clipboard.isEmpty).toBe(true);
		expect(cut.event.defaultPrevented).toBe(false);

		openFolder([entry('a', 'a.txt')], 'drop');
		pick('a');
		const copy = clipboardEvent('copy');
		events().clipboardOut(copy.event, false);
		expect(clipboard.isEmpty).toBe(true);
		expect(copy.event.defaultPrevented).toBe(false);
	});
});

describe('Escape', () => {
	it('gives up a cut and says so', () => {
		openFolder([entry('a', 'a.txt')]);
		pick('a');
		events().cutKey();
		expect(events().dropCut()).toBe(true);
		expect(clipboard.isEmpty).toBe(true);
	});

	it('leaves a copy held, and has nothing to give up when empty', () => {
		openFolder([entry('a', 'a.txt')]);
		pick('a');
		events().copyKey();
		expect(events().dropCut()).toBe(false);
		expect(clipboard.items.map((item) => item.id)).toEqual(['a']);
		clipboard.clear();
		expect(events().dropCut()).toBe(false);
	});
});

describe('the paste event and the end of the session', () => {
	it('sends the files pasted from the computer to the folder on screen', () => {
		openFolder([entry('a', 'a.txt')]);
		const file = new File(['x'], 'b.txt', { type: 'text/plain' });
		const { event } = clipboardEvent('paste', [{ kind: 'file', getAsFile: () => file }]);
		events().paste(event);
		expect(event.defaultPrevented).toBe(true);
		expect(sendFiles).toHaveBeenCalledTimes(1);
	});

	it('clears what is held', () => {
		openFolder([entry('a', 'a.txt')]);
		pick('a');
		events().copyKey();
		events().clear();
		expect(clipboard.isEmpty).toBe(true);
	});
});
