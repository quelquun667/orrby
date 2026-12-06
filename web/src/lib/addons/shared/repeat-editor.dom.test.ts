import { flushSync, mount, unmount } from 'svelte';
import { afterEach, describe, expect, it } from 'vitest';
import { overwriteGetLocale } from '#lib/paraglide/runtime.js';
import RepeatEditorHost from './RepeatEditorHost.test-host.svelte';
import { defaultRule, type RepeatRule } from './repeat.ts';

/*
 * The repeat editor on its own (#68): the fields of each frequency, the
 * summary line, the error of a refused field next to it, and the rule only
 * the device understands.
 */

let mounted: object[] = [];
afterEach(() => {
	for (const c of mounted) void unmount(c);
	mounted = [];
	document.body.innerHTML = '';
	overwriteGetLocale(() => 'en');
});

async function settle() {
	for (let i = 0; i < 4; i++) {
		await Promise.resolve();
		flushSync();
		await new Promise((resolve) => setTimeout(resolve, 5));
	}
}

type Props = {
	rule?: RepeatRule | null;
	start?: string;
	foreign?: string | null;
	disabled?: boolean;
};

async function show(props: Props = {}) {
	const seen: { rule: RepeatRule | null; replaceRule: boolean } = {
		rule: props.rule ?? null,
		replaceRule: false
	};
	mounted.push(
		mount(RepeatEditorHost, {
			target: document.body,
			props: { start: '2026-12-07', ...props, seen }
		})
	);
	await settle();
	return seen;
}

const q = <T extends HTMLElement>(selector: string) => document.querySelector<T>(selector)!;
const change = async (el: HTMLInputElement | HTMLSelectElement, value: string) => {
	el.value = value;
	el.dispatchEvent(new Event('input', { bubbles: true }));
	el.dispatchEvent(new Event('change', { bubbles: true }));
	await settle();
};
const summary = () => document.querySelector('[data-slot="repeat-summary"]')?.textContent;
const alerts = () => [...document.querySelectorAll('[role="alert"]')].map((a) => a.textContent);

describe('the fields of each repeat', () => {
	it('shows nothing but the choice while it does not repeat', async () => {
		await show();
		expect(q<HTMLSelectElement>('#t-repeat').value).toBe('none');
		expect(document.querySelector('[data-slot="repeat-interval"]')).toBeNull();
		expect(summary()).toBeUndefined();
	});

	it('says "every 2 weeks on Monday and Thursday, 10 times" for the rule of the brief', async () => {
		const seen = await show({ start: '2026-12-07' });
		await change(q('#t-repeat'), 'weekly');
		await change(q('#t-interval'), '2');
		q<HTMLButtonElement>('button[aria-label="Thursday"]').click();
		await settle();
		document.querySelectorAll<HTMLInputElement>('input[name="t-end"]')[2].click();
		await settle();
		await change(q('#t-count'), '10');
		expect(summary()).toBe('Every 2 weeks on Monday and Thursday, 10 times');
		expect(seen.rule).toEqual({
			freq: 'weekly',
			interval: 2,
			days: ['MO', 'TH'],
			monthly: null,
			until: null,
			count: 10
		});
	});

	it('says the same in French, with the names of the days of the language', async () => {
		overwriteGetLocale(() => 'fr');
		await show({
			rule: {
				...defaultRule('weekly', '2026-12-07'),
				interval: 2,
				count: 10,
				days: ['MO', 'TH']
			}
		});
		expect(summary()).toBe('Toutes les 2 semaines le lundi et le jeudi, 10 fois');
		expect(q('button[aria-label="jeudi"]')).not.toBeNull();
		expect(q('[data-slot="repeat-days"]').textContent).toContain('L');
	});

	it('offers the day, the rank and "the last" for a month, and keeps the one chosen', async () => {
		// 2026-12-29 is a Tuesday, the 5th and last of December.
		const seen = await show({ start: '2026-12-29' });
		await change(q('#t-repeat'), 'monthly');
		const labels = [...document.querySelectorAll('#t-monthly option')].map(
			(o) => o.textContent
		);
		expect(labels).toEqual([
			'On day 29, or the last day of shorter months',
			'On the fifth Tuesday',
			'On the last Tuesday'
		]);
		await change(q('#t-monthly'), 'last');
		expect(seen.rule?.monthly).toEqual({ nth: -1, weekday: 'TU' });
		expect(summary()).toBe('Monthly on the last Tuesday');
	});

	it('follows a new start: the weekday ticked by itself, the day of the month', async () => {
		const seen = await show({ start: '2026-12-07' });
		await change(q('#t-repeat'), 'weekly');
		expect(seen.rule?.days).toEqual(['MO']);
		q<HTMLInputElement>('#t-start').value = '2026-12-10';
		q<HTMLInputElement>('#t-start').dispatchEvent(new Event('input', { bubbles: true }));
		await settle();
		expect(seen.rule?.days).toEqual(['TH']);
		expect(alerts()).toEqual([]);
	});

	it('says every year on the day of the start, with no option', async () => {
		await show({ start: '2026-03-15' });
		await change(q('#t-repeat'), 'yearly');
		expect(q('[data-slot="repeat-year"]').textContent?.trim()).toBe('Every year on 15 March');
		expect(summary()).toBe('Yearly on 15 March');
	});
});

describe('the errors of the rule, on their field', () => {
	it('says an interval out of range next to it, and hides the summary', async () => {
		await show({ rule: defaultRule('daily', '2026-12-07') });
		await change(q('#t-interval'), '0');
		expect(q('#t-interval').getAttribute('aria-invalid')).toBe('true');
		expect(q('#t-interval-error').textContent).toBe(
			'The interval must be a number from 1 to 999.'
		);
		expect(summary()).toBeUndefined();
	});

	it('says a number of times out of range next to it', async () => {
		await show({ rule: { ...defaultRule('daily', '2026-12-07'), count: 5 } });
		await change(q('#t-count'), '1000');
		expect(q('#t-count-error').textContent).toBe('The number of times must be from 1 to 999.');
	});

	it('says an end before the start next to the date', async () => {
		await show({ rule: { ...defaultRule('daily', '2026-12-07'), until: '2026-12-07' } });
		const until = q<HTMLInputElement>('#t-until');
		expect(until.disabled).toBe(false);
		await change(until, '2026-12-01');
		expect(q('#t-until-error').textContent).toBe('The end cannot come before the start.');
	});

	it('asks for at least one day', async () => {
		await show({ rule: defaultRule('weekly', '2026-12-07') });
		q<HTMLButtonElement>('button[aria-label="Monday"]').click();
		await settle();
		expect(alerts()).toEqual(['Choose at least one day.']);
	});
});

describe('a rule only the device understands', () => {
	const foreign = 'FREQ=MONTHLY;BYDAY=MO,TU;BYSETPOS=1';

	it('keeps the fields off, with the notice and the button', async () => {
		const seen = await show({ foreign });
		expect(q('[data-slot="repeat-foreign"]').textContent).toContain(
			'Repeat set on your device: only the first date shows here.'
		);
		expect(q<HTMLSelectElement>('#t-repeat').disabled).toBe(true);
		expect(seen.replaceRule).toBe(false);
	});

	it('changes nothing until the question is answered, and "Cancel" leaves it as it was', async () => {
		const seen = await show({ foreign });
		const replace = [...document.querySelectorAll<HTMLButtonElement>('button')].find(
			(b) => b.textContent?.trim() === 'Replace the rule'
		)!;
		replace.click();
		await settle();
		const box = document.querySelector('[role="dialog"][data-state="open"]')!;
		expect(box.textContent).toContain(
			'Your device’s rule will be replaced by this one, on all your devices.'
		);
		[...box.querySelectorAll<HTMLButtonElement>('button')]
			.find((b) => b.textContent?.trim() === 'Cancel')!
			.click();
		await settle();
		expect(seen.replaceRule).toBe(false);
		expect(q<HTMLSelectElement>('#t-repeat').disabled).toBe(true);
	});

	it('turns the fields on once confirmed, and says it is replaced on saving', async () => {
		const seen = await show({ foreign });
		[...document.querySelectorAll<HTMLButtonElement>('button')]
			.find((b) => b.textContent?.trim() === 'Replace the rule')!
			.click();
		await settle();
		[...document.querySelectorAll<HTMLButtonElement>('[role="dialog"] button')]
			.find((b) => b.textContent?.trim() === 'Replace')!
			.click();
		await settle();
		expect(seen.replaceRule).toBe(true);
		expect(q<HTMLSelectElement>('#t-repeat').disabled).toBe(false);
		expect(q('[data-slot="repeat-replaced"]')).not.toBeNull();
	});
});

describe('when it is off', () => {
	it('disables every control but keeps the rule in view', async () => {
		await show({ rule: defaultRule('weekly', '2026-12-07'), disabled: true });
		for (const c of document.querySelectorAll<HTMLElement>('select, input, button')) {
			if (c.id === 't-start') continue;
			expect((c as HTMLInputElement).disabled, c.outerHTML.slice(0, 80)).toBe(true);
		}
	});
});
