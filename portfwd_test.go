package main

import "testing"

func TestParsePortMapping(t *testing.T) {
	tests := []struct {
		name    string
		input   string
		want    portMapping
		wantErr bool
	}{
		{
			name:  "valid",
			input: "8080:80",
			want:  portMapping{HostPort: "8080", ContainerPort: "80"},
		},
		{name: "missing separator", input: "8080", wantErr: true},
		{name: "empty host", input: ":80", wantErr: true},
		{name: "empty container", input: "8080:", wantErr: true},
		{name: "zero", input: "0:80", wantErr: true},
		{name: "too high", input: "8080:70000", wantErr: true},
		{name: "not number", input: "http:80", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parsePortMapping(tt.input)
			if (err != nil) != tt.wantErr {
				t.Fatalf("parsePortMapping(%q) error = %v, wantErr %v", tt.input, err, tt.wantErr)
			}
			if tt.wantErr {
				return
			}
			if got != tt.want {
				t.Fatalf("parsePortMapping(%q) = %+v, want %+v", tt.input, got, tt.want)
			}
		})
	}
}

func TestGuestIPFromFibTrie(t *testing.T) {
	data := `
Main:
  +-- 0.0.0.0/0 3 0 5
     |-- 127.0.0.0
        /8 host LOCAL
        |-- 127.0.0.1
           /32 host LOCAL
     |-- 192.168.64.0
        /24 link UNICAST
        |-- 192.168.64.2
           /32 host LOCAL
`
	got, err := guestIPFromFibTrie(data)
	if err != nil {
		t.Fatal(err)
	}
	if got != "192.168.64.2" {
		t.Fatalf("guestIPFromFibTrie = %q, want 192.168.64.2", got)
	}
}
