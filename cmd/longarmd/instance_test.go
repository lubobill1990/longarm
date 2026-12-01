package main

import "testing"

// --instance is found before the commands exist; a command's own
// arguments after "--" never count.
func TestInstanceArg(t *testing.T) {
	for _, c := range []struct {
		args []string
		env  string
		want string
		err  bool
	}{
		{[]string{"status"}, "", "", false},
		{[]string{"status"}, "work", "work", false},
		{[]string{"--instance", "home", "status"}, "work", "home", false},
		{[]string{"login", "--instance=home", "hub.example.com"}, "", "home", false},
		{[]string{"run", "--", "--instance", "x"}, "", "", false},
		{[]string{"status", "--instance"}, "", "", true},
	} {
		got, err := instanceArg(c.args, c.env)
		if got != c.want || (err != nil) != c.err {
			t.Errorf("%v (env %q): %q %v", c.args, c.env, got, err)
		}
	}
}
