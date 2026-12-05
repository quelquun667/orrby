import { describe, expect, it } from 'vitest';
import { ApiError } from '#lib/api/client.ts';
import { createPendingGroup } from './pending-group.svelte.ts';
import {
	copyWasStopped,
	offsiteChanges,
	offsiteDraftOf,
	offsiteErrorText,
	offsiteOf,
	offsiteRequest,
	offsiteRunBlock,
	offsiteSaveFailure,
	OFFSITE_ERROR_CODES,
	RESTORE_S3_REASONS,
	restoreS3ReasonText,
	validateBucketForm,
	validateOffsite,
	type OffsiteDraft
} from './offsite.ts';
import { bucketView, resumable, resumeUrlFor } from './restore.ts';
import { shouldPoll } from './rules.ts';
import type { RestoreUpload } from './types.ts';
import * as m from '#lib/paraglide/messages.js';

/*
 * The off-site copy screens' decisions: can a setting that cannot work be
 * sent (never), which fields say what, and what the restore from a bucket
 * shows for what the server says.
 */
const empty = offsiteOf({});
const saved = offsiteOf({
	offsite: {
		...empty,
		enabled: true,
		s3: {
			endpoint: 'https://s3.example.org',
			region: '',
			bucket: 'alex-copies',
			prefix: 'orrby-backups/',
			pathStyle: false,
			accessKeySet: true,
			secretKeySet: true
		}
	}
});
const valid: OffsiteDraft = {
	enabled: true,
	keep: '14',
	endpoint: 'https://s3.example.org',
	region: '',
	bucket: 'alex-copies',
	prefix: 'orrby-backups/',
	pathStyle: false,
	accessKey: 'AKIA',
	secretKey: 'secret'
};

describe('what the browser refuses before PUT /admin/backup/offsite', () => {
	it('lets a complete form through', () => {
		expect(validateOffsite(valid, empty)).toEqual({});
	});

	it('refuses the switch turned on over an empty form, field by field', () => {
		const draft = { ...offsiteDraftOf(empty), enabled: true };
		expect(validateOffsite(draft, empty)).toEqual({
			endpoint: 'required',
			bucket: 'required',
			accessKey: 'required',
			secretKey: 'required'
		});
	});

	it.each([
		['endpoint', { endpoint: '' }, 'required'],
		['endpoint', { endpoint: 'ftp://x' }, 'invalid'],
		['bucket', { bucket: '' }, 'required'],
		['bucket', { bucket: 'A' }, 'invalid'],
		['prefix', { prefix: '' }, 'required'],
		['prefix', { prefix: '/' }, 'invalid'],
		['prefix', { prefix: 'a/../b' }, 'invalid'],
		['accessKey', { accessKey: '' }, 'required'],
		['secretKey', { secretKey: '  ' }, 'required'],
		['keep', { keep: '0' }, 'keep'],
		['keep', { keep: '366' }, 'keep'],
		['keep', { keep: '' }, 'keep'],
		['keep', { keep: '1.5' }, 'keep']
	] as const)('refuses %s when it is %j', (field, change, problem) => {
		expect(validateOffsite({ ...valid, ...change }, empty)[field]).toBe(problem);
	});

	it('does not need the region or the path-style switch', () => {
		expect(validateOffsite({ ...valid, region: '', pathStyle: true }, empty)).toEqual({});
	});

	it('keeps the saved keys only for the same address and bucket', () => {
		const same = { ...valid, accessKey: '', secretKey: '' };
		expect(validateOffsite(same, saved)).toEqual({});
		// A trailing slash is the same address.
		expect(validateOffsite({ ...same, endpoint: 'https://s3.example.org/' }, saved)).toEqual(
			{}
		);
		expect(validateOffsite({ ...same, bucket: 'other-bucket' }, saved)).toEqual({
			accessKey: 'required',
			secretKey: 'required'
		});
		expect(validateOffsite({ ...same, endpoint: 'https://s3.other.org' }, saved)).toEqual({
			accessKey: 'required',
			secretKey: 'required'
		});
	});

	it('asks for the other key when only one is typed', () => {
		const same = { ...valid, accessKey: 'AKIA', secretKey: '' };
		expect(validateOffsite(same, saved)).toEqual({ secretKey: 'required' });
	});

	it('checks nothing when the switch is off, and sends the saved setting with it off', () => {
		const off = { ...valid, enabled: false, endpoint: '', keep: '0' };
		expect(validateOffsite(off, saved)).toEqual({});
		const request = offsiteRequest(off, saved);
		expect(request.enabled).toBe(false);
		expect(request.s3.endpoint).toBe('https://s3.example.org');
		expect(request.s3.accessKey).toBe('');
		expect(request.keep).toBe(saved.keep);
	});

	it('counts the changes the save bar shows', () => {
		expect(offsiteChanges(offsiteDraftOf(saved), saved)).toBe(0);
		expect(offsiteChanges({ ...offsiteDraftOf(saved), keep: '30' }, saved)).toBe(1);
		expect(
			offsiteChanges({ ...offsiteDraftOf(saved), accessKey: 'k', secretKey: 's' }, saved)
		).toBe(2);
		expect(offsiteChanges({ ...offsiteDraftOf(saved), enabled: false }, saved)).toBe(1);
		expect(offsiteChanges({ ...offsiteDraftOf(empty), enabled: false, keep: '3' }, empty)).toBe(
			0
		);
	});

	it('sends the keys as typed, and nothing else secret', () => {
		const body = offsiteRequest({ ...valid, endpoint: ' https://s3.example.org ' }, empty);
		expect(body.s3).toMatchObject({
			endpoint: 'https://s3.example.org',
			accessKey: 'AKIA',
			secretKey: 'secret'
		});
		expect(body.keep).toBe(14);
	});
});

describe('the words of the contract', () => {
	it('has its own text for each code of a failed copy', () => {
		const texts = OFFSITE_ERROR_CODES.map((code) => offsiteErrorText(code));
		expect(new Set(texts).size).toBe(texts.length);
		expect(offsiteErrorText('offsite_something_new')).toBe(m.offsite_error_failed());
	});

	it('has its own text for each reason of an unreadable bucket', () => {
		const texts = [...RESTORE_S3_REASONS].map((reason) => restoreS3ReasonText(reason));
		expect(texts.every((text) => text !== m.restore_err_storage())).toBe(true);
		expect(restoreS3ReasonText(undefined)).toBe(m.restore_err_storage());
		expect(restoreS3ReasonText('new_reason')).toBe(m.restore_err_storage());
	});

	it('maps the fields of a 422 to the form, by the names of the contract', () => {
		const failure = offsiteSaveFailure(
			new ApiError(422, 'validation', 'x', {
				fields: {
					's3.endpoint': 'invalid',
					's3.prefix': 'required',
					's3.accessKey': 'required'
				}
			})
		);
		expect(Object.keys(failure?.fields ?? {}).sort()).toEqual([
			'accessKey',
			'endpoint',
			'prefix'
		]);
	});

	it('shows the lines of a failed probe, the overlap, and says nothing for a cancelled confirmation', () => {
		const findings = [{ id: 's3.reach', status: 'problem', reason: 'dns' }] as never;
		expect(
			offsiteSaveFailure(new ApiError(422, 'storage_test_failed', 'x', { findings }))
				?.findings
		).toEqual(findings);
		expect(
			offsiteSaveFailure(new ApiError(400, 'offsite_overlaps_storage', 'x'))?.fields.prefix
		).toBe(m.offsite_err_overlap());
		expect(offsiteSaveFailure(new ApiError(0, 'cancelled', 'x'))).toBeNull();
	});

	it('refuses to list a bucket without its address, name or keys', () => {
		const blank = {
			endpoint: '',
			region: '',
			bucket: '',
			prefix: '',
			accessKey: '',
			secretKey: '',
			pathStyle: false
		};
		expect(Object.keys(validateBucketForm(blank)).sort()).toEqual([
			'accessKey',
			'bucket',
			'endpoint',
			'secretKey'
		]);
		expect(validateBucketForm({ ...valid })).toEqual({});
	});

	it('explains why "Copy now" is not offered', () => {
		expect(offsiteRunBlock(empty, 0)).toBe('needs_on');
		expect(offsiteRunBlock(saved, 1)).toBe('needs_save');
		expect(offsiteRunBlock(saved, 0)).toBeNull();
		expect(offsiteRunBlock({ ...saved, running: {} as never }, 0)).toBe('running');
	});

	it('tells a copy stopped by Orrby from a failed one', () => {
		expect(copyWasStopped({ ok: false, error: null })).toBe(true);
		expect(copyWasStopped({ ok: false, error: { code: 'offsite_denied' } })).toBe(false);
		expect(copyWasStopped({ ok: true, error: null })).toBe(false);
	});

	it('polls while a copy runs, not otherwise', () => {
		expect(shouldPoll({ running: null, offsite: { ...saved, running: {} as never } })).toBe(
			true
		);
		expect(shouldPoll({ running: null, offsite: saved })).toBe(false);
		expect(shouldPoll({ running: null })).toBe(false);
	});
});

describe('the restore from a bucket, from what the server says', () => {
	const s3: RestoreUpload = {
		id: 'u1',
		size: 100,
		received: 40,
		name: 'orrby-backup-20261204T030000Z.orrby',
		source: 's3',
		s3: {
			endpoint: 'https://s3.example.org',
			region: '',
			bucket: 'b',
			prefix: 'p/',
			pathStyle: false
		}
	};

	it('shows nothing for no upload or an upload from a file', () => {
		expect(bucketView(null).kind).toBe('none');
		expect(bucketView({ upload: { ...s3, source: 'file' }, download: null }).kind).toBe('none');
	});

	it('follows a running download, resumes a stopped or failed one, and knows a whole one', () => {
		expect(
			bucketView({ upload: s3, download: { upload_id: 'u1', state: 'running', error: null } })
				.kind
		).toBe('running');
		const stopped = bucketView({
			upload: s3,
			download: { upload_id: 'u1', state: 'stopped', error: null }
		});
		expect(stopped).toMatchObject({ kind: 'resume', reason: 'stopped' });
		const failed = bucketView({
			upload: s3,
			download: {
				upload_id: 'u1',
				state: 'failed',
				error: { code: 'restore_s3_changed', message: 'x' }
			}
		});
		expect(failed).toMatchObject({ kind: 'resume', reason: 'failed' });
		expect(bucketView({ upload: { ...s3, received: 100 }, download: null }).kind).toBe('done');
	});

	it('never lets a file continue the upload a bucket fills', () => {
		expect(resumable({ upload: s3 })).toBeNull();
		const file = { name: s3.name, size: s3.size, lastModified: 1 };
		expect(resumeUrlFor(file, null, s3, 'https://x/up/')).toBeNull();
		expect(resumeUrlFor(file, null, { ...s3, source: 'file' }, 'https://x/up/')).toBe(
			'https://x/up/u1'
		);
	});
});

describe('the one "Save" of two forms', () => {
	it('adds the counts, saves the forms that changed, and lets each have its turn', async () => {
		const group = createPendingGroup();
		const calls: string[] = [];
		const a = {
			count: 1,
			save: async () => {
				calls.push('a');
				throw new Error('a refused');
			},
			discard() {}
		};
		const b = { count: 2, save: async () => void calls.push('b'), discard() {} };
		const c = { count: 0, save: async () => void calls.push('c'), discard() {} };
		const offs = [group.register(a), group.register(b), group.register(c)];
		expect(group.source.count).toBe(3);
		await expect(group.source.save()).rejects.toThrow('a refused');
		expect(calls).toEqual(['a', 'b']);
		offs[0]();
		expect(group.source.count).toBe(2);
	});
});
