// Christmas skin, all of December (the browser's date). A plain script in <head>: the class is set before the first paint.
if (new Date().getMonth() === 11) document.documentElement.classList.add('is-xmas');
