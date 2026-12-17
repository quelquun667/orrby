import type { FilesEncryption, FilesEncryptionCheck, RecoveryKeyFile } from '#lib/api/types.ts';

/** Test data of the encryption screens: plain facts, no assertion in it, no real key. */
const GB = 1024 ** 3;

export function enc(over: Partial<FilesEncryption> = {}): FilesEncryption {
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
		versionsKept: 0,
		...over
	};
}

/** A pass in progress, 12 400 of 48 213 files. */
export function pass(over: Partial<FilesEncryption> = {}): FilesEncryption {
	return enc({
		state: 'encrypting',
		keyId: '3f9a1c7d52be08a4',
		recoveryShownAt: 1_797_000_000,
		objectsTotal: 48213,
		objectsDone: 12400,
		bytesTotal: 112 * GB,
		bytesDone: 31 * GB,
		rate: 77 * 1024 ** 2,
		etaSeconds: 1080,
		startedAt: 1_797_000_100,
		...over
	});
}

export function check(over: Partial<FilesEncryptionCheck> = {}): FilesEncryptionCheck {
	return {
		versioning: 'off',
		objectLock: 'off',
		replication: 'off',
		warnings: [],
		objects: 48213,
		bytes: 112 * GB,
		...over
	};
}

/** A made-up file: the text is not a key. */
export function keyFile(over: Partial<RecoveryKeyFile> = {}): RecoveryKeyFile {
	return {
		keyId: '3f9a1c7d52be08a4',
		fileName: 'orrby-recovery-key-3f9a1c7d52be08a4.txt',
		text: 'made-up recovery file for a test\n',
		...over
	};
}
