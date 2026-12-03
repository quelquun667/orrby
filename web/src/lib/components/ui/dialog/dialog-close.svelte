<script lang="ts">
	import { Dialog as DialogPrimitive } from 'bits-ui';

	let { ref = $bindable(null), ...restProps }: DialogPrimitive.CloseProps = $props();
</script>

<!-- A button in a form submits it unless told otherwise: Cancel placed before
     the submit button would then catch Enter in a field and close the dialog
     instead of confirming it. A caller can still pass another type. -->
<DialogPrimitive.Close bind:ref data-slot="dialog-close" type="button" {...restProps} />
