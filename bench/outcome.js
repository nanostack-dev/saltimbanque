() => JSON.stringify({
	at: location.pathname + location.search,
	title: document.title,
	text: document.body.innerText.length > 300 ? document.body.innerText.slice(0, 60) + '... ' + document.body.innerText.length : document.body.innerText,
	values: [...document.querySelectorAll('input')].map(i => i.type === 'checkbox' ? i.checked : i.value),
	scripts: document.scripts.length,
	requests: performance.getEntriesByType('resource').length,
	events: window.events || null,
	visits: history.length,
})
