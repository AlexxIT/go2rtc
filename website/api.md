---
title: API
layout: page
sidebar: false
footer: false
search: false
---

<script setup>
import {onMounted, onBeforeUnmount, ref, watch} from 'vue';
import {useData} from 'vitepress';
import {data} from '/website/api.data.mjs';
import '@scalar/api-reference/style.css';

const {isDark} = useData();
const container = ref(null);
const error = ref('');
const mounted = ref(false);
let createApiReference;
let instance;
let disposed = false;

function mountReference() {
    if (!createApiReference || !container.value) return;

    instance?.destroy();
    instance = createApiReference(container.value, {
        ...data.config,
        forceDarkModeState: isDark.value ? 'dark' : 'light',
    });
}

onMounted(async () => {
    mounted.value = true;
    try {
        const scalar = await import('@scalar/api-reference');
        if (disposed) return;
        createApiReference = scalar.createApiReference;
        mountReference();
    } catch (e) {
        if (disposed) return;
        error.value = 'Failed to load API reference.';
        console.error(e);
    }
});

watch(isDark, mountReference);

onBeforeUnmount(() => {
    disposed = true;
    instance?.destroy();
});
</script>

<div class="api-reference vp-raw" :class="mounted && isDark ? 'dark-mode' : 'light-mode'">
    <p v-if="error" role="alert">{{ error }}</p>
    <div ref="container" v-html="data.html"></div>
</div>

<style scoped>
.api-reference {
    --scalar-custom-header-height: var(--vp-nav-height);
    --scalar-content-max-width: 100%;
    width: 100%;
}
</style>
