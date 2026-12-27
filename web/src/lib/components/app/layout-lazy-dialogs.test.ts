import { readFileSync } from 'node:fs';
import { describe, expect, it } from 'vitest';

/*
 * The rename and move dialogs bring the file actions (the upload queue, the
 * conflict questions) with them, so the app layout fetches them only when one
 * opens: `onDemand` keeps them out of the idle fetch, and `now` turns true
 * with the state that opens them. A `now` that stays false would leave the
 * dialog unmounted for good; no `onDemand` would put them back at the opening.
 */
const layout = readFileSync(
	new URL('../../../routes/(app)/+layout.svelte', import.meta.url),
	'utf8'
);
const script = layout.slice(layout.indexOf('<script'), layout.indexOf('</script>'));

function deferredFor(component: string): string {
	const match = layout.match(
		new RegExp(
			`<Deferred\\s+load=\\{\\(\\) => import\\('[^']*${component}\\.svelte'\\)\\}[^>]*/>`
		)
	);
	if (!match) throw new Error(`no Deferred loads ${component}`);
	return match[0];
}

describe('the rename and move dialogs in the app layout', () => {
	it('are not imported statically', () => {
		expect(script).not.toMatch(/from\s+'[^']*(NameDialog|MoveDialog)[^']*'/);
	});

	it('load only when a rename or a new folder is asked for', () => {
		const tag = deferredFor('NameDialog');
		expect(tag).toMatch(/\sonDemand[\s/]/);
		expect(tag).toContain('now={shell.dialog !== null}');
	});

	it('load only when a move is asked for', () => {
		const tag = deferredFor('MoveDialog');
		expect(tag).toMatch(/\sonDemand[\s/]/);
		expect(tag).toContain('now={shell.moving !== null}');
	});
});
