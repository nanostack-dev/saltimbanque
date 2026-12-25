() => {
	window.events = {};
	for (const type of ['pointerdown', 'mousedown', 'mouseup', 'click', 'input'])
		window.addEventListener(type, e => { if (e.isTrusted) window.events[type] = (window.events[type] || 0) + 1; }, true);
}
