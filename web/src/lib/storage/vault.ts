import type { AdminStorage, VaultLockReason } from '#lib/api/types.ts';
import * as m from '#lib/paraglide/messages.js';

/*
 * The vault (the secrets store) as the person reads it: why it is locked and
 * what to do, what a reset erases, and the word to type to confirm it.
 */

type Message = (params?: Record<string, string | number>) => string;
const messages = m as unknown as Record<string, Message | undefined>;

/** Every reason the server can give (secrets.LockReason). */
export const LOCK_REASONS: readonly VaultLockReason[] = [
	'missing',
	'unreadable',
	'invalid',
	'not_regular',
	'wrong_key'
];

/** Why the vault is locked and what to do, with the key file's path. */
export function lockText(
	reason: VaultLockReason | '',
	path: string
): { text: string; todo: string } {
	const key = `admin_vault_reason_${reason}`;
	const text = messages[key]?.({ path });
	const todo = messages[`${key}_todo`]?.({ path });
	// A reason this version does not know: say it is locked and point to the reset.
	return { text: text ?? m.admin_vault_why(), todo: todo ?? m.admin_vault_reset_after() };
}

/**
 * How an S3 key shows: `set` (stored and readable), `unreadable` (the vault
 * lists it but is locked, so the server cannot say it is set), or `unset`.
 */
export function keyState(
	storage: AdminStorage,
	which: 'accessKey' | 'secretKey'
): 'set' | 'unreadable' | 'unset' {
	const stored = which === 'accessKey' ? storage.s3?.accessKeySet : storage.s3?.secretKeySet;
	if (stored) return 'set';
	const name = which === 'accessKey' ? 's3.default.access_key' : 's3.default.secret_key';
	if (storage.vault.locked && storage.vault.secrets.some((secret) => secret.name === name)) {
		return 'unreadable';
	}
	return 'unset';
}

/**
 * The name of a stored secret in words; an unknown one keeps its technical
 * name. The two-step sign-in keys (`user.<id>.totp.*`) name their account when
 * `usernames` knows it.
 */
export function secretLabel(name: string, usernames?: ReadonlyMap<number, string>): string {
	const totp = /^user\.(\d+)\.totp\./.exec(name);
	if (totp) {
		const who = usernames?.get(Number(totp[1]));
		return who === undefined
			? m.admin_vault_secret_totp_anon()
			: m.admin_vault_secret_totp_named({ name: who });
	}
	return messages[`admin_vault_secret_${name.replaceAll('.', '_')}`]?.() ?? name;
}

/** The word to type before a reset. Case, accents and surrounding spaces do not matter. */
export function resetWord(): string {
	return m.admin_vault_reset_word();
}

const fold = (value: string): string =>
	value.normalize('NFD').replace(/\p{M}/gu, '').trim().toLocaleLowerCase();

export function confirmMatches(typed: string): boolean {
	return typed.trim() !== '' && fold(typed) === fold(resetWord());
}
