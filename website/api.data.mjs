import {readFile} from 'node:fs/promises';
import {renderApiReferenceToString} from '@scalar/server-side-rendering';

export default {
    watch: ['./public/api/openapi.yaml'],

    async load([file]) {
        const config = {
            content: await readFile(file, 'utf8'),
            theme: 'default',
            layout: 'modern',
            showSidebar: true,
            hideClientButton: true,
            hideDarkModeToggle: true,
            showDeveloperTools: 'never',
            darkMode: false,
        };

        return {config, html: await renderApiReferenceToString(config)};
    },
};
