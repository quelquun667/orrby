import { readFileSync } from 'node:fs';
import { afterEach, describe, expect, it } from 'vitest';
import { explorer } from '#lib/files/explorer.svelte.ts';
import { timeMachine } from './mode.svelte.ts';
import { paletteCommands } from '#lib/palette/commands.ts';

/*
 * In the past nothing writes: the explorer turns off mayChange and mayUpload,
 * and every way to write (the shortcuts, the phone's "+" button, the context
 * menu, the rows' drag and drop, the palette) reads them. The one paste
 * handler (the layout's) does nothing in the past.
 */
const source = (path: string) => readFileSync(new URL(path, import.meta.url), 'utf8');

afterEach(() => {
	timeMachine.close();
	explorer.status = 'loading';
});

describe('the explorer in the past', () => {
	it('may neither change nor upload, and may again once back at the present', () => {
		explorer.status = 'ready';
		explorer.access = 'full';
		expect(explorer.mayChange).toBe(true);
		expect(explorer.mayUpload).toBe(true);
		timeMachine.open = true;
		timeMachine.at = 1_700_000_000;
		expect(timeMachine.past).toBe(true);
		expect(explorer.mayChange).toBe(false);
		expect(explorer.mayUpload).toBe(false);
		timeMachine.close();
		expect(explorer.mayChange).toBe(true);
	});

	it('offers no writing command in the palette', () => {
		const ids = (mayChange: boolean) =>
			paletteCommands({
				onExplorer: true,
				mayChange,
				mayUpload: mayChange,
				uploadRoot: null,
				added: []
			}).map((c) => c.id);
		expect(ids(true)).toEqual(expect.arrayContaining(['new-folder', 'upload']));
		expect(ids(false)).not.toContain('new-folder');
		expect(ids(false)).not.toContain('upload');
	});
});

describe('every way to write reads the gate', () => {
	const layout = source('../../routes/(app)/+layout.svelte');

	it('guards the new-folder, upload, rename and delete shortcuts', () => {
		expect(layout).toMatch(/'new-folder'\) \{\s*if \(!explorer\.mayChange\) return;/);
		expect(layout).toMatch(/'upload'\) \{\s*if \(!explorer\.mayUpload\) return;/);
		expect(layout).toMatch(/'rename'\) \{[^}]*if \(!explorer\.mayChange/);
		expect(layout).toMatch(/'trash'\) \{\s*if \(!explorer\.mayChange/);
	});

	it('hides the phone "+" button while the time bar is open, and in the past', () => {
		expect(layout).toMatch(
			/\{#if shell\.isPhone && onExplorer && explorer\.mayUpload && !timeMachine\.open\}/
		);
	});

	it('gives a row no drag, no drop of files and no move target in the past', () => {
		const row = source('../components/app/FileItem.svelte');
		expect(row).toContain('draggable={explorer.mayChange}');
		expect(row).toContain('move: explorer.mayChange ?');
		expect(row).toContain('upload: explorer.mayUpload ?');
		const page = source('../components/app/ExplorerPage.svelte');
		expect(page).toContain('upload: explorer.mayUpload ? explorer.target : null');
	});

	it('leaves the writing entries out of the context menu', () => {
		const menu = source('../components/app/FileMenu.svelte');
		expect(menu.match(/\{#if explorer\.mayChange\}/g)?.length).toBeGreaterThanOrEqual(2);
	});

	it('pastes nothing in the past: the one paste handler reads the time machine', () => {
		expect(layout).toMatch(
			/onpaste=\{\(event\) => \{[^}]*!timeMachine\.past && clipboardApplies/
		);
		for (const path of [
			'../components/app/ExplorerPage.svelte',
			'../components/app/FileItem.svelte'
		])
			expect(source(path)).not.toMatch(/onpaste|'paste'/);
	});
});
