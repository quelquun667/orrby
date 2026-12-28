import { readFileSync } from 'node:fs';
import { describe, expect, it } from 'vitest';

/*
 * When the code of the rename, new folder or move dialog cannot be fetched, the
 * layout gives the gesture up and says so (`onfail`): a dialog that opened by
 * itself at the retry, 10 s later, would surprise (#166).
 */
const layout = readFileSync(
	new URL('../../../routes/(app)/+layout.svelte', import.meta.url),
	'utf8'
);

function deferredFor(component: string): string {
	const match = layout.match(
		new RegExp(
			`<Deferred\\s+load=\\{\\(\\) => import\\('[^']*${component}\\.svelte'\\)\\}[^>]*/>`
		)
	);
	if (!match) throw new Error(`no Deferred loads ${component}`);
	return match[0];
}

function body(name: string): string {
	const start = layout.indexOf(`function ${name}(`);
	if (start < 0) throw new Error(`no function ${name}`);
	return layout.slice(start, layout.indexOf('\n\t}', start));
}

describe('the rename and move dialogs that cannot be fetched', () => {
	it('give the rename or new folder up and say so', () => {
		expect(deferredFor('NameDialog')).toContain('onfail={giveUpDialog}');
		expect(body('giveUpDialog')).toContain('shell.dialog = null');
		expect(body('giveUpDialog')).toContain('toast.error(files_action_unavailable())');
	});

	it('give the move up and say so', () => {
		expect(deferredFor('MoveDialog')).toContain('onfail={giveUpMoving}');
		expect(body('giveUpMoving')).toContain('shell.moving = null');
		expect(body('giveUpMoving')).toContain('toast.error(files_action_unavailable())');
	});
});
