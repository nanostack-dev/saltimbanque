// As in ../../commands_expects_test.go.
const checks = {
  text: 'toHaveText', contains: 'toContainText', class: 'toHaveClass', 'contains-class': 'toContainClass', id: 'toHaveId',
  role: 'toHaveRole', values: 'toHaveValues', name: 'toHaveAccessibleName', description: 'toHaveAccessibleDescription',
  'error-message': 'toHaveAccessibleErrorMessage', attribute: 'toHaveAttribute', 'has-attribute': 'toHaveAttribute',
  property: 'toHaveJSProperty', css: 'toHaveCSS', 'in-viewport': 'toBeInViewport', indeterminate: 'toBeChecked', url: 'toHaveURL',
};

const propertyValue = v => {
  if (v === null || typeof v !== 'object' || Array.isArray(v))
    return v;
  return 'date' in v ? new Date(v.date) : Object.fromEntries(Object.entries(v).map(([key, value]) => [key, propertyValue(value)]));
};

export default ({ expect, locate, matcher }) => ({
  commands: {
    assert: async (r, a) => {
      const target = a.next();
      let e = expect(target === 'page' ? r.page : locate(r.at, target)), name = a.next();
      if (name === 'not') {
        e = e.not;
        name = a.next();
      }
      const [check, arg] = name.split(/:(.*)/s);
      const list = arg === undefined ? [] : [arg];
      if (check === 'property') {
        list.push(propertyValue(JSON.parse(a.next())));
      } else if (!['in-viewport', 'indeterminate', 'has-attribute'].includes(check)) {
        const want = matcher(a.next());
        list.push(Array.isArray(want) ? want.map(text => text.startsWith('/') ? matcher(text) : text) : want);
      }
      const o = a.options();
      await e[checks[check]](...list, {
        ...o.timeout,
        ...(o.has('ignorecase') ? { ignoreCase: true } : {}),
        ...(o.has('innertext') ? { useInnerText: true } : {}),
        ...(o.has('pseudo') ? { pseudo: o.get('pseudo') } : {}),
        ...(o.has('ratio') ? { ratio: Number(o.get('ratio')) } : {}),
        ...(check === 'indeterminate' ? { indeterminate: true } : {}),
      });
    },
  },
});
