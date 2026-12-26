// As in ../../commands_certificates_test.go.
const clients = {};

export const certificatesOf = by => Object.entries(by).map(([origin, name]) => ({ origin, cert: Buffer.from(clients[name].cert), key: Buffer.from(clients[name].key) }));

export default ({ ask }) => ({
  commands: {
    'cert-server': async (r, a) => {
      for (const name of ['alice', 'bob'])
        clients[name] ??= await ask({ op: 'client', path: name });
      r.vars.CERTS_HOST = 'localhost:' + (await ask({ op: 'certified', server: r.server.server, path: a.rest().replaceAll('+', ' ') })).port;
      r.vars.CERTS = `https://${r.vars.CERTS_HOST}`;
    },
  },
  options: {
    certificates: value => ({ clientCertificates: certificatesOf(JSON.parse(value)) }),
  },
});
