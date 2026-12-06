<script lang="ts">
	import Field from '#lib/components/auth/Field.svelte';
	import Switch from '#lib/components/ui/switch/switch.svelte';
	import * as m from '#lib/paraglide/messages.js';

	/*
	 * The fields of an S3 service, shared by the setup (the "Storage" step),
	 * the off-site copy of the backups and the restore from a bucket: address,
	 * region, folder, bucket, the two keys and path-style addressing. It draws
	 * grid cells only (no wrapper): the caller gives the two-column grid
	 * (`grid gap-4 sm:grid-cols-2`) and puts its own buttons after the cells.
	 * It knows nothing of the field names of its caller: every callback gets
	 * the short key (`endpoint`, `region`, `prefix`, `bucket`, `accessKey`,
	 * `secretKey`, `pathStyle`).
	 */
	export type S3Key = 'endpoint' | 'region' | 'prefix' | 'bucket' | 'accessKey' | 'secretKey';

	export interface S3Values {
		endpoint: string;
		region: string;
		/** Optional in the setup's form (`S3Config`): empty means the root. */
		prefix?: string;
		bucket: string;
		accessKey: string;
		secretKey: string;
		pathStyle: boolean;
	}

	let {
		values = $bindable(),
		idPrefix = 's3',
		errorFor = () => null,
		onblur = () => {},
		oninput = () => {},
		prefixLabel = m.field_s3_prefix(),
		prefixHint = m.field_s3_prefix_hint(),
		prefixPlaceholder = 'orrby/',
		keysSaved = false,
		keysHint,
		disabled = false
	}: {
		values: S3Values;
		/** Prefix of the ids (`s3-endpoint`, `s3-bucket`...). */
		idPrefix?: string;
		errorFor?: (key: S3Key) => string | null;
		onblur?: (key: S3Key) => void;
		/** A field was typed in, or (`pathStyle`) the switch was flipped. */
		oninput?: (key: S3Key | 'pathStyle') => void;
		prefixLabel?: string;
		prefixHint?: string;
		prefixPlaceholder?: string;
		/** Both keys are saved: the fields say so, and empty means "keep them". */
		keysSaved?: boolean;
		/** Replaces the hint under the keys when none is saved yet. */
		keysHint?: string;
		disabled?: boolean;
	} = $props();

	const keyPlaceholder = $derived(keysSaved ? m.field_s3_key_saved_placeholder() : undefined);
	const keyHint = $derived(keysSaved ? m.field_s3_key_saved_hint() : keysHint);
</script>

<Field
	class="sm:col-span-2"
	id="{idPrefix}-endpoint"
	label={m.field_s3_endpoint()}
	bind:value={values.endpoint}
	error={errorFor('endpoint')}
	placeholder="https://s3.example.org"
	autocomplete="off"
	autocapitalize="none"
	spellcheck={false}
	{disabled}
	onblur={() => onblur('endpoint')}
	oninput={() => oninput('endpoint')}
/>
<Field
	id="{idPrefix}-region"
	label={m.field_s3_region()}
	bind:value={values.region}
	placeholder="us-east-1"
	autocomplete="off"
	autocapitalize="none"
	spellcheck={false}
	{disabled}
	oninput={() => oninput('region')}
/>
<Field
	id="{idPrefix}-prefix"
	label={prefixLabel}
	hint={prefixHint}
	bind:value={values.prefix}
	error={errorFor('prefix')}
	placeholder={prefixPlaceholder}
	autocomplete="off"
	autocapitalize="none"
	spellcheck={false}
	{disabled}
	onblur={() => onblur('prefix')}
	oninput={() => oninput('prefix')}
/>
<Field
	id="{idPrefix}-bucket"
	label={m.field_s3_bucket()}
	bind:value={values.bucket}
	error={errorFor('bucket')}
	autocomplete="off"
	autocapitalize="none"
	spellcheck={false}
	{disabled}
	onblur={() => onblur('bucket')}
	oninput={() => oninput('bucket')}
/>
<Field
	id="{idPrefix}-access-key"
	label={m.field_s3_access_key()}
	bind:value={values.accessKey}
	error={errorFor('accessKey')}
	placeholder={keyPlaceholder}
	hint={keyHint}
	autocomplete="off"
	autocapitalize="none"
	spellcheck={false}
	{disabled}
	onblur={() => onblur('accessKey')}
	oninput={() => oninput('accessKey')}
/>
<Field
	id="{idPrefix}-secret-key"
	label={m.field_s3_secret_key()}
	bind:value={values.secretKey}
	error={errorFor('secretKey')}
	placeholder={keyPlaceholder}
	password
	autocomplete="off"
	{disabled}
	onblur={() => onblur('secretKey')}
	oninput={() => oninput('secretKey')}
/>
<div class="flex items-center gap-3 sm:col-span-2">
	<Switch
		bind:checked={values.pathStyle}
		aria-labelledby="{idPrefix}-path-style-label"
		aria-describedby="{idPrefix}-path-style-hint"
		{disabled}
		onCheckedChange={() => oninput('pathStyle')}
	/>
	<div class="min-w-0">
		<p id="{idPrefix}-path-style-label" class="font-semibold">
			{m.field_s3_path_style()}
		</p>
		<p id="{idPrefix}-path-style-hint" class="text-sm text-muted-foreground">
			{m.field_s3_path_style_hint()}
		</p>
	</div>
</div>
