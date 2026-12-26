// The guides stay open beside the text where there is room.
const menu = document.querySelector('.guides details'), wide = matchMedia('(min-width: 761px)');
const place = () => { menu.open = wide.matches; };
wide.addEventListener('change', place); place();

// The part that is on the screen has another weight in the list.
const parts = [...document.querySelectorAll('.parts a')];
const heads = parts.map(a => document.getElementById(decodeURIComponent(a.hash.slice(1))));
const follow = () => {
  let at = 0;
  heads.forEach((h, i) => { if (h && h.getBoundingClientRect().top < 140) at = i; });
  parts.forEach((a, i) => a.classList.toggle('here', i === at));
};
if (parts.length) { addEventListener('scroll', follow, { passive: true }); follow(); }
