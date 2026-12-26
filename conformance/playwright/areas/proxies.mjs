// As in ../../commands_proxies_test.go.
export const proxyOf = ({ server, user, password, bypass }) => ({
  server, ...(user !== undefined ? { username: user, password } : {}), ...(bypass ? { bypass: bypass.join(',') } : {}),
});

export const credentialsOf = value => [value].flat().map(({ user, password, origin, always }) => ({
  username: user, password, ...(origin ? { origin } : {}), ...(always ? { send: 'always' } : {}),
}));

export default ({ ask, equal, unquote }) => ({
  commands: {
    'proxy-login': (r, a) => ask({ op: 'login', server: r.server.server, path: unquote(a.next()) }),
    proxied: async (r, a) => equal((await ask({ op: 'proxied', server: r.server.server })).hosts ?? [], JSON.parse(a.next())),
    login: (r, a) => {
      const list = credentialsOf(JSON.parse(a.next()));
      return r.context.setHTTPCredentials(list.length ? list : null);
    },
  },
  options: {
    proxy: value => ({ proxy: proxyOf(JSON.parse(value)) }),
    login: value => ({ httpCredentials: credentialsOf(JSON.parse(value)) }),
  },
  launches: { through: value => ({ proxy: proxyOf(JSON.parse(value)) }) },
});
