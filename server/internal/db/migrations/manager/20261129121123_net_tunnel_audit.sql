-- Tunnels between computers (#18406, docs/protocol/protocol.md "Tunnels between computers (net.*)"): one row per
-- net.dial that reached the manager, refused or accepted. Machines, a port, times and byte counts only: never a byte
-- of what went through, never a credential.
--   from_machine / to_machine: the computer that asked and the one it named (as asked when it is unknown).
--   port: the target's loopback port; via: which command asked (ssh-proxy, forward, socks).
--   started_at / ended_at: a refusal has both; an accepted tunnel is inserted open with no end and updated when it
--   ends. bytes_out went from from_machine to to_machine, bytes_in back.
--   state: open, done (ended by its two ends), refused, cut (ended by the manager: policy, revocation, an end going
--   offline, a manager restart) or failed (an error or an abort from an end); code is the nodeproto.NetCode* or
--   NetCut* reason, error the message.
CREATE TABLE IF NOT EXISTS net_tunnel_audit (
    id           text PRIMARY KEY,
    started_at   timestamptz NOT NULL DEFAULT now(),
    ended_at     timestamptz,
    from_machine text NOT NULL,
    to_machine   text NOT NULL,
    port         integer NOT NULL DEFAULT 0,
    via          text NOT NULL DEFAULT '',
    bytes_out    bigint NOT NULL DEFAULT 0,
    bytes_in     bigint NOT NULL DEFAULT 0,
    state        text NOT NULL,
    code         text NOT NULL DEFAULT '',
    error        text NOT NULL DEFAULT '',
    CONSTRAINT net_tunnel_audit_state_check CHECK (state IN ('open', 'done', 'refused', 'cut', 'failed')),
    CONSTRAINT net_tunnel_audit_via_check CHECK (via IN ('', 'ssh-proxy', 'forward', 'socks')),
    CONSTRAINT net_tunnel_audit_port_range CHECK (port BETWEEN 0 AND 65535),
    CONSTRAINT net_tunnel_audit_bytes_nonnegative CHECK (bytes_out >= 0 AND bytes_in >= 0),
    CONSTRAINT net_tunnel_audit_open_has_no_end CHECK ((state = 'open') = (ended_at IS NULL))
);
CREATE INDEX IF NOT EXISTS net_tunnel_audit_started ON net_tunnel_audit (started_at);
CREATE INDEX IF NOT EXISTS net_tunnel_audit_open ON net_tunnel_audit (state) WHERE state = 'open';
