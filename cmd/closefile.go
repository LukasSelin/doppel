package cmd

import "io"

// closeInto closes c and, when nothing failed before it, reports the close
// error through err. A write can fail as late as Close (a full disk, a network
// mount), and a report that was cut short must not exit 0. Deferred against a
// named result.
func closeInto(c io.Closer, err *error) {
	if cerr := c.Close(); cerr != nil && *err == nil {
		*err = cerr
	}
}
