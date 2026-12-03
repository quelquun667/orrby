import { describe, expect, it } from 'vitest';
import { conflictPrompt } from './conflict.svelte.ts';
import { collectAnswers, type Conflict } from './conflicts.ts';

function conflict(name: string): Conflict {
	return {
		incoming: { name, isDir: false, size: 1 },
		existing: { id: name, name, isDir: false, size: 2 }
	} as Conflict;
}

const tick = () => new Promise((resolve) => setTimeout(resolve, 0));

describe('the conflict question', () => {
	// Escape closes the dialog, which answers "Skip, for this one only": the
	// next conflict must open at once, with the count of those still to come.
	it('moves on to the next conflict after an Escape, and counts what is left', async () => {
		const seen: { name: string; remaining: number }[] = [];
		const answers = collectAnswers(
			[conflict('a'), conflict('b'), conflict('c')],
			(next, remaining) => {
				seen.push({ name: next.incoming.name, remaining });
				return conflictPrompt.ask(next, remaining);
			}
		);
		await tick();
		expect(conflictPrompt.current?.conflict.incoming.name).toBe('a');
		expect(conflictPrompt.current?.remaining).toBe(2);

		conflictPrompt.answer({ choice: 'skip', all: false }); // Escape
		await tick();
		expect(conflictPrompt.current?.conflict.incoming.name).toBe('b');
		expect(conflictPrompt.current?.remaining).toBe(1);

		conflictPrompt.answer({ choice: 'skip', all: false });
		await tick();
		expect(conflictPrompt.current?.conflict.incoming.name).toBe('c');
		expect(conflictPrompt.current?.remaining).toBe(0);

		conflictPrompt.answer({ choice: 'keep', all: false });
		const done = await answers;
		expect(conflictPrompt.current).toBeNull();
		expect([...done.entries()]).toEqual([
			['a', 'skip'],
			['b', 'skip'],
			['c', 'keep']
		]);
		expect(seen.map((s) => s.remaining)).toEqual([2, 1, 0]);
	});
});
