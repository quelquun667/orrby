import { describe, expect, it } from 'vitest';
import {
	buildRequest,
	checkStep,
	defaultForm,
	firstStepWithErrors,
	mountsFolder,
	setMountReadOnly,
	stepOfField,
	toggleMount,
	validateAll,
	validateStep
} from './model.ts';

function filled() {
	const form = defaultForm();
	form.username = 'alex';
	form.password = 'correct-horse-9';
	return form;
}

describe('validateStep', () => {
	it('checks the account with the shared rules, under the API field names', () => {
		expect(validateStep('account', defaultForm())).toEqual({
			'admin.username': 'required',
			'admin.password': 'required'
		});
		const form = filled();
		form.username = 'Alex';
		form.password = 'short';
		expect(validateStep('account', form)).toEqual({
			'admin.username': 'invalid',
			'admin.password': 'too_short'
		});
		expect(validateStep('account', filled())).toEqual({});
	});

	it('needs nothing for the audience and the summary', () => {
		expect(validateStep('audience', defaultForm())).toEqual({});
		expect(validateStep('summary', defaultForm())).toEqual({});
	});

	it('needs the S3 fields only when the managed space is on S3', () => {
		const form = filled();
		expect(validateStep('storage', form)).toEqual({});
		form.backend = 's3';
		expect(Object.keys(validateStep('storage', form)).sort()).toEqual([
			'storage.s3.accessKey',
			'storage.s3.bucket',
			'storage.s3.endpoint',
			'storage.s3.secretKey'
		]);
		form.mode = 'mounted';
		form.mounts = [{ path: '/mnt/a', readOnly: true }];
		expect(validateStep('storage', form)).toEqual({});
	});

	it('refuses an S3 endpoint that is not an http(s) URL', () => {
		const form = filled();
		form.backend = 's3';
		Object.assign(form.s3, { endpoint: 'minio', bucket: 'b', accessKey: 'a', secretKey: 's' });
		expect(validateStep('storage', form)).toEqual({ 'storage.s3.endpoint': 'invalid' });
		form.s3.endpoint = 'https://minio.lan:9000';
		expect(validateStep('storage', form)).toEqual({});
	});

	it('refuses a bucket name S3 would refuse, and an endpoint with a path', () => {
		const form = filled();
		form.backend = 's3';
		Object.assign(form.s3, {
			endpoint: 'https://s3.example.org',
			bucket: 'orrby-files',
			accessKey: 'a',
			secretKey: 's'
		});
		expect(checkStep('storage', form)).toEqual({});
		for (const bucket of ['Orrby', 'ab', 'a_b_c', '-abc', 'abc-', 'x'.repeat(64)]) {
			form.s3.bucket = bucket;
			expect(checkStep('storage', form), bucket).toEqual({
				'storage.s3.bucket': 'invalid'
			});
		}
		form.s3.bucket = 'a.b-c';
		expect(checkStep('storage', form)).toEqual({});
		form.s3.endpoint = 'https://s3.example.org/bucket';
		expect(checkStep('storage', form)).toEqual({ 'storage.s3.endpoint': 'invalid' });
		form.s3.endpoint = 'https://s3.example.org/';
		expect(checkStep('storage', form)).toEqual({});
	});

	it('checks the optional prefix and sends it only when filled', () => {
		const form = filled();
		form.backend = 's3';
		Object.assign(form.s3, {
			endpoint: 'http://minio:9000',
			bucket: 'orrby',
			accessKey: 'a',
			secretKey: 's'
		});
		expect(checkStep('storage', form)).toEqual({});
		expect(buildRequest(form).storage.s3).not.toHaveProperty('prefix');
		form.s3.prefix = 'orrby/files';
		expect(checkStep('storage', form)).toEqual({});
		expect(buildRequest(form).storage.s3?.prefix).toBe('orrby/files');
		for (const prefix of ['a b', '../x', 'a/../b', 'é']) {
			form.s3.prefix = prefix;
			expect(checkStep('storage', form), prefix).toEqual({
				'storage.s3.prefix': 'invalid'
			});
		}
	});

	it('needs at least one folder for existing folders and for both', () => {
		const form = filled();
		form.mode = 'mounted';
		expect(validateStep('storage', form)).toEqual({ 'storage.mounts': 'required' });
		form.mode = 'both';
		expect(validateStep('storage', form)).toEqual({ 'storage.mounts': 'required' });
		form.mounts = toggleMount([], '/mnt/photos', true);
		expect(validateStep('storage', form)).toEqual({});
	});

	it('validateAll merges every step', () => {
		const form = defaultForm();
		form.mode = 'mounted';
		expect(Object.keys(validateAll(form)).sort()).toEqual([
			'admin.password',
			'admin.username',
			'storage.mounts'
		]);
	});
});

describe('mountsFolder', () => {
	it('is the parent of the detected folders', () => {
		expect(mountsFolder(['/mnt/photos', '/mnt/musique'])).toBe('/mnt');
		expect(mountsFolder(['/srv/orrby/mounts/photos'])).toBe('/srv/orrby/mounts');
		expect(mountsFolder(['/photos'])).toBe('/');
	});

	it('falls back to the Docker default when nothing is detected', () => {
		expect(mountsFolder([])).toBe('/mnt');
	});
});

describe('stepOfField', () => {
	it('maps API field names to steps', () => {
		expect(stepOfField('admin.username')).toBe('account');
		expect(stepOfField('admin.password')).toBe('account');
		expect(stepOfField('audience')).toBe('audience');
		expect(stepOfField('storage.s3.bucket')).toBe('storage');
		expect(stepOfField('storage.mounts')).toBe('storage');
	});

	it('finds the earliest step with an error', () => {
		expect(firstStepWithErrors({})).toBeNull();
		expect(firstStepWithErrors({ 'storage.mounts': 'required' })).toBe(2);
		expect(
			firstStepWithErrors({ 'storage.mounts': 'required', 'admin.username': 'taken' })
		).toBe(0);
	});
});

describe('buildRequest', () => {
	it('sends the local managed space with no S3 and no folders', () => {
		const form = filled();
		form.mounts = [{ path: '/mnt/leftover', readOnly: false }];
		expect(buildRequest(form)).toEqual({
			admin: { username: 'alex', password: 'correct-horse-9' },
			audience: 'personal',
			storage: { mode: 'managed', backend: 'local', mounts: [] }
		});
	});

	it('sends S3 for the managed space, trimmed, with a default region', () => {
		const form = filled();
		form.audience = 'team';
		form.backend = 's3';
		form.s3 = {
			endpoint: ' https://s3.example.org ',
			region: '',
			bucket: 'orrby ',
			accessKey: 'AK',
			secretKey: 'SK',
			pathStyle: false
		};
		const { storage, audience } = buildRequest(form);
		expect(audience).toBe('team');
		expect(storage.s3).toEqual({
			endpoint: 'https://s3.example.org',
			region: 'us-east-1',
			bucket: 'orrby',
			accessKey: 'AK',
			secretKey: 'SK',
			pathStyle: false
		});
	});

	it('drops the backend and S3 for existing folders only', () => {
		const form = filled();
		form.mode = 'mounted';
		form.backend = 's3';
		form.mounts = [{ path: '/mnt/photos', readOnly: true }];
		expect(buildRequest(form).storage).toEqual({
			mode: 'mounted',
			backend: 'local',
			mounts: [{ path: '/mnt/photos', readOnly: true }]
		});
	});

	it('sends both the backend and the folders for "both"', () => {
		const form = filled();
		form.mode = 'both';
		form.mounts = [{ path: '/mnt/media', readOnly: false }];
		expect(buildRequest(form).storage).toEqual({
			mode: 'both',
			backend: 'local',
			mounts: [{ path: '/mnt/media', readOnly: false }]
		});
	});
});

describe('mounts', () => {
	it('ticks a folder read-only, then unticks it', () => {
		const ticked = toggleMount([], '/mnt/a', true);
		expect(ticked).toEqual([{ path: '/mnt/a', readOnly: true }]);
		expect(toggleMount(ticked, '/mnt/a', true)).toEqual(ticked);
		expect(toggleMount(ticked, '/mnt/a', false)).toEqual([]);
	});

	it('switches read-only for one folder only', () => {
		const mounts = [
			{ path: '/mnt/a', readOnly: true },
			{ path: '/mnt/b', readOnly: true }
		];
		expect(setMountReadOnly(mounts, '/mnt/b', false)).toEqual([
			{ path: '/mnt/a', readOnly: true },
			{ path: '/mnt/b', readOnly: false }
		]);
	});
});

/* S3 is offered since phase 3: the server accepts it, so the wizard no longer refuses it. */
describe('storage field names', () => {
	it('shows the field on the storage step', () => {
		expect(stepOfField('storage.backend')).toBe('storage');
	});
});
