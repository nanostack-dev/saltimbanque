// Plays the video that an input element holds and says what it saw. The tests of saltimbanque and
// the conformance runner of Playwright use it.
async input => {
  const video = document.createElement('video');
  video.muted = true;
  video.src = URL.createObjectURL(input.files[0]);
  await new Promise((ok, no) => {
    video.onloadeddata = ok;
    video.onerror = () => no(new Error('cannot play the video: ' + video.error.message));
  });
  const width = video.videoWidth, height = video.videoHeight;
  const picture = new OffscreenCanvas(width, height).getContext('2d', { willReadFrequently: true });
  // In three steps for each part of a color: 0 is none, 1 is half, and 2 is all of it.
  const names = { 200: 'red', '020': 'green', '002': 'blue', 222: 'white', '000': 'black', 111: 'gray' };
  const colorAt = (x, y) => {
    const steps = [...picture.getImageData(x, y, 1, 1).data].slice(0, 3).map(v => v < 70 ? 0 : v < 185 ? 1 : 2).join('');
    return names[steps] ?? steps;
  };
  const colors = [];
  let end = '', corner = '';
  for (let at = 0; at < video.duration; at += 0.1) {
    // On a busy machine, the picture can come after the event that the seek is over.
    const shown = new Promise(ok => video.requestVideoFrameCallback(ok));
    await new Promise(ok => {
      video.onseeked = ok;
      video.currentTime = at;
    });
    await Promise.race([shown, new Promise(ok => setTimeout(ok, 500))]);
    picture.drawImage(video, 0, 0);
    end = colorAt(width / 2, height / 2);
    corner = colorAt(width - 15, height - 15);
    if (colors.at(-1) !== end)
      colors.push(end);
  }
  return { width, height, seconds: video.duration, colors, end, corner };
}
