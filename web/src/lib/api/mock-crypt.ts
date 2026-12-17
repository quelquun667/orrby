/*
 * The encryption of the files in the mock API (1.12.0, `FilesCryptApi`): the
 * state of the section on Administration > Storage, the nine routes and the
 * demos of `&mockCrypt=`. Pure functions on a plain state, kept in the mock's
 * storage like the storage move. It follows the contract of the routes
 * (types.ts); the real server replaces it. No real key is made here: the
 * recovery file holds a made-up text.
 */
import { ApiError } from './client.ts';
import type {
	FilesCryptProblem,
	FilesCryptWarning,
	FilesEncryption,
	FilesEncryptionCheck,
	FilesEncryptionStart,
	RecoveryKeyFile
} from './types.ts';

const GB = 1024 ** 3;
const MB = 1024 ** 2;

/** A pass started from the page takes this long, then ends by itself. */
export const CRYPT_RUN_MS = 20_000;

/** `?mockCrypt=`: the state the demo opens in (npm run dev:mock). */
export const CRYPT_DEMOS = [
	'off',
	'warnings',
	'prepared',
	'encrypting',
	'paused_outage',
	'paused_problems',
	'on',
	'decrypting',
	'decrypt_problems',
	'old_storage',
	'old_encrypted'
] as const;
export type CryptDemo = (typeof CRYPT_DEMOS)[number];

/** What the mock remembers about the encryption (kept under `MockStorage.crypt`). */
export interface MockCrypt {
	encryption: FilesEncryption;
	/** What the bucket keeps, as `check` tells it. */
	warnings: FilesCryptWarning[];
	/** The bucket of an old storage kept in the clear (`old_storage_plain`). */
	oldBucket?: string;
	/** Part of the pass done, 0 to 1; it follows the clock while the pass runs. */
	fraction: number;
	/** Epoch ms of the last advance of `fraction`. */
	tickedMs?: number;
	problemList: FilesCryptProblem[];
}

const DEMO_KEY_ID = '3f9a1c7d52be08a4';
const OBJECTS = 4820;
const BYTES = 38 * GB;

function blank(): FilesEncryption {
	return {
		state: 'off',
		paused: false,
		waitingForBackup: false,
		objectsTotal: 0,
		objectsDone: 0,
		bytesTotal: 0,
		bytesDone: 0,
		problems: 0,
		blockingProblems: 0,
		versionsRemoved: 0,
		versionsKept: 0
	};
}

/** The setup with `encrypt: true`: the key is made and the state stays off until the start. */
export function preparedCrypt(): MockCrypt {
	const crypt = emptyCrypt();
	crypt.encryption.keyId = DEMO_KEY_ID;
	return crypt;
}

/** The vault reset while files are encrypted: the recovery key is required, and must be this server's. */
export function checkRecoveryForReset(crypt: MockCrypt | undefined, recoveryKey?: string): void {
	const enc = crypt?.encryption;
	if (!enc || enc.state === 'off') return;
	need(recoveryKey !== undefined && recoveryKey !== '', 409, 'files_encrypted');
	if (!recoveryKey!.includes(enc.keyId ?? '')) {
		throw new ApiError(422, 'validation', 'Some fields are invalid', {
			fields: { recoveryKey: 'invalid' }
		});
	}
}

export function emptyCrypt(): MockCrypt {
	return { encryption: blank(), warnings: [], fraction: 0, problemList: [] };
}

const iso = (ms: number) => Math.floor(ms / 1000);

function problemsOf(count: number): FilesCryptProblem[] {
	const names = ['Scan facture 2024.pdf', 'IMG_2231.jpg', 'Backup compta.zip'];
	return Array.from({ length: count }, (_, i) => ({
		key: `orrby/ab/cd/${(0xa1b2c3 + i * 977).toString(16)}`,
		kind:
			i === 0
				? ('mismatch' as const)
				: i === 1
					? ('read_failed' as const)
					: ('damaged' as const),
		nodeName: names[i % names.length]
	}));
}

function progressOf(crypt: MockCrypt, nowMs: number): void {
	const enc = crypt.encryption;
	const running = (enc.state === 'encrypting' || enc.state === 'decrypting') && !enc.paused;
	enc.objectsTotal = enc.state === 'off' && enc.objectsDone === 0 ? 0 : OBJECTS;
	enc.bytesTotal = enc.objectsTotal > 0 ? BYTES : 0;
	const done = enc.state === 'on' ? 1 : enc.state === 'off' ? 0 : Math.min(1, crypt.fraction);
	if (enc.state === 'off' && enc.finishedAt !== undefined) {
		enc.objectsDone = OBJECTS;
		enc.bytesDone = BYTES;
	} else {
		enc.objectsDone = Math.floor(OBJECTS * done);
		enc.bytesDone = Math.floor(BYTES * done);
	}
	if (running) {
		enc.rate = 77 * MB;
		enc.etaSeconds = Math.max(1, Math.round((1 - done) * (CRYPT_RUN_MS / 1000)));
	} else {
		delete enc.rate;
		delete enc.etaSeconds;
	}
	void nowMs;
}

/** The pass follows the clock; true when something changed. */
export function advanceCrypt(crypt: MockCrypt | undefined, nowMs: number): boolean {
	if (!crypt) return false;
	const enc = crypt.encryption;
	if (enc.state !== 'encrypting' && enc.state !== 'decrypting') return false;
	if (enc.paused) {
		crypt.tickedMs = nowMs;
		return false;
	}
	const last = crypt.tickedMs ?? nowMs;
	crypt.fraction = Math.min(1, crypt.fraction + (nowMs - last) / CRYPT_RUN_MS);
	crypt.tickedMs = nowMs;
	if (crypt.fraction >= 1) {
		enc.state = enc.state === 'encrypting' ? 'on' : 'off';
		enc.finishedAt = iso(nowMs);
		enc.problems = 0;
		enc.blockingProblems = 0;
		crypt.problemList = [];
		crypt.fraction = 1;
	}
	progressOf(crypt, nowMs);
	return true;
}

/** Whether a demo keeps an old S3 storage (the card of the old storage, and its sentence). */
export function demoKeepsOldS3(demo: CryptDemo): boolean {
	return demo === 'old_storage' || demo === 'old_encrypted';
}

/** The answer of GET /admin/storage: null on the local disk. */
export function encryptionOf(
	backend: 'local' | 's3',
	crypt: MockCrypt | undefined
): FilesEncryption | null {
	if (backend !== 's3') return null;
	return { ...(crypt ?? emptyCrypt()).encryption };
}

/** Puts the state a demo opens in. */
export function seedCrypt(nowMs: number, demo: CryptDemo): MockCrypt {
	const crypt = emptyCrypt();
	const enc = crypt.encryption;
	const key = () => {
		enc.keyId = DEMO_KEY_ID;
	};
	switch (demo) {
		case 'warnings':
			crypt.warnings = ['versions_history', 'replication'];
			break;
		case 'old_storage':
			crypt.warnings = ['old_storage_plain'];
			crypt.oldBucket = 'orrby-old';
			break;
		case 'old_encrypted':
			// A move from S3 to S3 made while the files were encrypted: the old bucket is encrypted too.
			key();
			enc.recoveryShownAt = iso(nowMs - 2 * 86_400_000);
			enc.state = 'on';
			enc.finishedAt = iso(nowMs - 86_400_000);
			crypt.fraction = 1;
			break;
		case 'prepared':
			key();
			enc.recoveryShownAt = iso(nowMs - 3 * 60_000);
			break;
		case 'encrypting':
			key();
			enc.recoveryShownAt = iso(nowMs - 3_600_000);
			enc.state = 'encrypting';
			enc.startedAt = iso(nowMs - 5 * 60_000);
			crypt.fraction = 0.42;
			crypt.tickedMs = nowMs;
			enc.versionsRemoved = 12;
			break;
		case 'paused_outage':
			key();
			enc.recoveryShownAt = iso(nowMs - 3_600_000);
			enc.state = 'encrypting';
			enc.paused = true;
			enc.reason = 'service_down';
			enc.startedAt = iso(nowMs - 5 * 60_000);
			crypt.fraction = 0.42;
			break;
		case 'paused_problems':
			key();
			enc.recoveryShownAt = iso(nowMs - 3_600_000);
			enc.state = 'encrypting';
			enc.paused = true;
			enc.reason = 'problems';
			enc.startedAt = iso(nowMs - 5 * 60_000);
			crypt.fraction = 0.97;
			enc.problems = 3;
			enc.blockingProblems = 2;
			crypt.problemList = problemsOf(3);
			break;
		case 'on':
			key();
			enc.recoveryShownAt = iso(nowMs - 2 * 86_400_000);
			enc.state = 'on';
			enc.finishedAt = iso(nowMs - 86_400_000);
			enc.versionsRemoved = 12;
			crypt.fraction = 1;
			break;
		case 'decrypting':
			key();
			enc.recoveryShownAt = iso(nowMs - 2 * 86_400_000);
			enc.state = 'decrypting';
			enc.startedAt = iso(nowMs - 60_000);
			crypt.fraction = 0.3;
			crypt.tickedMs = nowMs;
			break;
		case 'decrypt_problems':
			key();
			enc.recoveryShownAt = iso(nowMs - 2 * 86_400_000);
			enc.state = 'decrypting';
			enc.paused = true;
			enc.reason = 'problems';
			enc.startedAt = iso(nowMs - 60_000);
			crypt.fraction = 0.98;
			enc.problems = 2;
			enc.blockingProblems = 0;
			crypt.problemList = problemsOf(3).slice(2).concat(problemsOf(2).slice(1, 2));
			break;
		default:
			break;
	}
	progressOf(crypt, nowMs);
	return crypt;
}

/** `check`: what the bucket keeps in the clear (the mock reads it from the demo). */
export function checkCrypt(
	backend: 'local' | 's3',
	crypt: MockCrypt | undefined
): FilesEncryptionCheck {
	if (backend !== 's3') {
		return {
			versioning: 'off',
			objectLock: 'off',
			replication: 'off',
			warnings: [],
			refusal: 'local_storage',
			objects: 0,
			bytes: 0
		};
	}
	const state = crypt ?? emptyCrypt();
	const warnings = state.warnings;
	const versioned = warnings.some((w) => w.startsWith('versions_'));
	return {
		versioning: versioned ? 'enabled' : 'off',
		objectLock: warnings.includes('object_lock') ? 'on' : 'off',
		replication: warnings.includes('replication') ? 'on' : 'off',
		...(versioned ? { canDeleteVersions: !warnings.includes('versions_kept') } : {}),
		warnings: [...warnings],
		objects: state.encryption.state === 'off' ? OBJECTS : state.encryption.objectsTotal,
		bytes: state.encryption.state === 'off' ? BYTES : state.encryption.bytesTotal,
		...(state.oldBucket ? { oldBucket: state.oldBucket } : {})
	};
}

function need(condition: boolean, status: number, code: string): void {
	if (!condition) throw fail(status, code);
}
function fail(status: number, code: string): ApiError {
	return new ApiError(status, code as never, code);
}

function onS3(backend: 'local' | 's3'): void {
	if (backend !== 's3') throw fail(409, 'local_storage');
}

/** `key`: makes the key in `off`, gives the same one again otherwise; notes the download. */
export function giveKey(backend: 'local' | 's3', crypt: MockCrypt, nowMs: number): RecoveryKeyFile {
	onS3(backend);
	const enc = crypt.encryption;
	enc.keyId ??= DEMO_KEY_ID;
	enc.recoveryShownAt = iso(nowMs);
	return {
		keyId: enc.keyId,
		fileName: `orrby-recovery-key-${enc.keyId}.txt`,
		// A made-up text: the mock holds no key.
		text: `Orrby recovery key (demo)\nkey ${enc.keyId}\nDEMO-DEMO-DEMO-DEMO-DEMO-DEMO\n`
	};
}

/** `start`: off to encrypting (or straight to on with nothing to do), or decrypting in `problems` back to encrypting. */
export function startCrypt(
	backend: 'local' | 's3',
	crypt: MockCrypt,
	request: FilesEncryptionStart,
	nowMs: number
): void {
	onS3(backend);
	const enc = crypt.encryption;
	if (request.keyStored !== true) {
		throw new ApiError(422, 'validation', 'Some fields are invalid', {
			fields: { keyStored: 'required' }
		});
	}
	if (crypt.warnings.length > 0 && request.acceptPlainCopies !== true) {
		throw fail(422, 'plain_copies_not_accepted');
	}
	need(enc.keyId !== undefined, 409, 'files_key_none');
	need(request.keyId === enc.keyId, 409, 'files_key_changed');
	need(enc.recoveryShownAt !== undefined, 409, 'recovery_not_downloaded');
	if (enc.state === 'decrypting' && enc.paused && enc.reason === 'problems') {
		enc.state = 'encrypting';
		enc.paused = false;
		delete enc.reason;
		crypt.fraction = 0.5;
		crypt.tickedMs = nowMs;
		progressOf(crypt, nowMs);
		return;
	}
	need(enc.state === 'off', 409, 'files_crypt_running');
	enc.startedAt = iso(nowMs);
	delete enc.finishedAt;
	enc.state = 'encrypting';
	enc.paused = false;
	crypt.fraction = 0;
	crypt.tickedMs = nowMs;
	progressOf(crypt, nowMs);
}

/** `disable`: on to decrypting, or encrypting in `problems` to decrypting. */
export function disableCrypt(backend: 'local' | 's3', crypt: MockCrypt, nowMs: number): void {
	onS3(backend);
	const enc = crypt.encryption;
	need(enc.state !== 'off', 409, 'files_crypt_off');
	const fromProblems = enc.state === 'encrypting' && enc.paused && enc.reason === 'problems';
	need(enc.state === 'on' || fromProblems, 409, 'files_crypt_running');
	enc.state = 'decrypting';
	enc.paused = false;
	delete enc.reason;
	enc.problems = 0;
	enc.blockingProblems = 0;
	crypt.problemList = [];
	crypt.fraction = fromProblems ? 0.1 : 0;
	crypt.tickedMs = nowMs;
	enc.startedAt = iso(nowMs);
	delete enc.finishedAt;
	progressOf(crypt, nowMs);
}

function running(crypt: MockCrypt): boolean {
	const enc = crypt.encryption;
	return (enc.state === 'encrypting' || enc.state === 'decrypting') && !enc.paused;
}

export function pauseCrypt(crypt: MockCrypt, nowMs: number): void {
	need(running(crypt), 409, 'not_running');
	const enc = crypt.encryption;
	advanceCrypt(crypt, nowMs);
	enc.paused = true;
	enc.reason = 'admin';
	progressOf(crypt, nowMs);
}

export function resumeCrypt(crypt: MockCrypt, nowMs: number): void {
	const enc = crypt.encryption;
	need(enc.paused, 409, 'not_paused');
	need(!(enc.reason === 'problems' && enc.blockingProblems > 0), 409, 'problems_left');
	enc.paused = false;
	delete enc.reason;
	crypt.tickedMs = nowMs;
	progressOf(crypt, nowMs);
}

export function retryCrypt(crypt: MockCrypt, nowMs: number): void {
	const enc = crypt.encryption;
	need(enc.paused, 409, 'not_paused');
	crypt.problemList = crypt.problemList.filter(
		(p) => p.kind !== 'mismatch' && p.kind !== 'read_failed'
	);
	enc.problems = crypt.problemList.length;
	enc.blockingProblems = 0;
	enc.paused = false;
	delete enc.reason;
	crypt.tickedMs = nowMs;
	progressOf(crypt, nowMs);
}

/** `approve`: the turning off ends, the files that cannot be read stay as stored. */
export function approveCrypt(crypt: MockCrypt, seen: number, nowMs: number): void {
	const enc = crypt.encryption;
	need(enc.state === 'decrypting' && enc.paused && enc.reason === 'problems', 409, 'not_allowed');
	need(seen === enc.problems, 409, 'problems_changed');
	enc.state = 'off';
	enc.paused = false;
	delete enc.reason;
	enc.finishedAt = iso(nowMs);
	crypt.fraction = 1;
	progressOf(crypt, nowMs);
}

export function cryptProblems(
	crypt: MockCrypt,
	cursor?: string
): { problems: FilesCryptProblem[]; next: string } {
	const from = cursor ? Number(cursor) : 0;
	const page = crypt.problemList.slice(from, from + 100);
	return {
		problems: page,
		next: from + 100 < crypt.problemList.length ? String(from + 100) : ''
	};
}
