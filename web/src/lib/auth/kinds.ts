import type { PasswordRule } from '#lib/api/types.ts';
import { getLocale } from '#lib/i18n/locale.ts';
import * as m from '#lib/paraglide/messages.js';
import { MIN_DISTINCT, missingKinds, type PasswordKind } from './rules.ts';

/*
 * The kinds of character of a password rule, in words (#275): "an
 * upper-case letter and a digit". The Share dialog says what a link
 * password lacks (sharing/messages.ts); accounts say what the rule asks for.
 */

const KIND_WORDS: Record<PasswordKind, () => string> = {
	upper: m.share_kind_upper,
	lower: m.share_kind_lower,
	digit: m.share_kind_digit,
	special: m.share_kind_special
};

/** The kinds `rule` asks for, in its order. */
function askedKinds(rule: PasswordRule): PasswordKind[] {
	return (['upper', 'lower', 'digit', 'special'] as const).filter((kind) => rule[kind]);
}

/** "une majuscule et un chiffre": kinds joined as the locale does. */
export function kindsInWords(kinds: readonly PasswordKind[]): string {
	return new Intl.ListFormat(getLocale(), { type: 'conjunction' }).format(
		kinds.map((kind) => KIND_WORDS[kind]())
	);
}

/**
 * The help under a new account password, built from the rule in force: the
 * length, and the kinds of character when the rule asks for some. Without
 * any (the default of accounts), the advice about a long sentence.
 */
export function passwordHint(rule: PasswordRule): string {
	return `${ruleHint(rule)} ${m.passwords_hint_account({ min: MIN_DISTINCT })}`;
}

function ruleHint(rule: PasswordRule): string {
	const asked = askedKinds(rule);
	if (asked.length === 0 && rule.minKinds === 0)
		return m.setup_password_hint({ min: rule.minLength });
	if (asked.length === 0)
		return m.passwords_hint_min_kinds({ min: rule.minLength, count: rule.minKinds });
	if (rule.minKinds > asked.length)
		return `${m.passwords_hint_kinds({ min: rule.minLength, kinds: kindsInWords(asked) })} ${m.passwords_hint_min_kinds_more({ count: rule.minKinds })}`;
	return m.passwords_hint_kinds({ min: rule.minLength, kinds: kindsInWords(asked) });
}

/** The message of `weak` for an account password: what it lacks, or what the rule asks for. */
export function passwordKindsMessage(rule: PasswordRule, password?: string): string {
	if (password !== undefined) {
		const missing = missingKinds(password, rule);
		if (missing.length > 0)
			return m.share_err_password_missing({ kinds: kindsInWords(missing) });
	}
	const asked = askedKinds(rule);
	if (asked.length === 0) return m.passwords_err_min_kinds({ count: rule.minKinds });
	if (rule.minKinds > asked.length)
		return `${m.passwords_err_needs({ kinds: kindsInWords(asked) })} ${m.passwords_hint_min_kinds_more({ count: rule.minKinds })}`;
	return m.passwords_err_needs({ kinds: kindsInWords(asked) });
}
