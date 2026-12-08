{
    const browse = document.getElementById('ufanet');
    const add = document.getElementById('ufanet-import');
    const status = document.getElementById('ufanet-status');
    const list = document.getElementById('ufanet-cameras');
    let sources = [];

    function sourceDescription(source) {
        return [...new Set([source.name, source.location, source.info].filter(Boolean))].join(' · ');
    }

    browse.addEventListener('click', async () => {
        browse.nextElementSibling.style.display = 'grid';
        browse.disabled = true;
        add.disabled = true;
        list.replaceChildren();
        sources = [];
        status.textContent = 'Loading cameras…';
        try {
            const response = await fetch(new URL('api/ufanet', location.href), {cache: 'no-store'});
            if (!response.ok) throw new Error(await response.text());
            const {sources: cameras} = await response.json();
            if (!Array.isArray(cameras)) throw new Error('Invalid camera catalog');
            for (const camera of cameras) {
                const row = document.createElement('li');
                row.textContent = sourceDescription(camera);
                list.append(row);
            }
            sources = cameras;
            status.textContent = sources.length + ' streams available';
        } catch (error) {
            status.textContent = error.message;
        } finally {
            browse.disabled = false;
            add.disabled = sources.length === 0;
        }
    });

    add.addEventListener('click', async () => {
        browse.disabled = true;
        add.disabled = true;
        status.textContent = 'Adding cameras…';
        let added = 0;
        let skipped = 0;
        const failed = [];
        try {
            for (const source of sources) {
                try {
                    const url = new URL('api/streams', location.href);
                    url.searchParams.set('name', source.id);
                    url.searchParams.set('src', source.url);
                    const response = await fetch(url, {
                        method: 'PUT',
                        headers: {'If-None-Match': '*'},
                        body: new URLSearchParams({comment: sourceDescription(source)}),
                    });
                    if (response.status === 412) {
                        skipped++;
                        continue;
                    }
                    if (!response.ok) throw new Error(await response.text());
                    added++;
                } catch (error) {
                    failed.push(source.name + ' (' + error.message.trim() + ')');
                }
            }
            status.textContent = 'Added ' + added + ', already present ' + skipped
                + (failed.length ? '. Failed to add ' + failed.join(', ') : '');
        } finally {
            browse.disabled = false;
            add.disabled = false;
        }
    });
}
