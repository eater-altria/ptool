package mtorrent

import "testing"

func TestProfileTotals(t *testing.T) {
	p := Profile{}
	if _, err := profileStatus(p); err == nil {
		t.Fatal("missing totals")
	}
	p.MemberCount.Downloaded = "100"
	p.MemberCount.Uploaded = "199"
	st, err := profileStatus(p)
	if err != nil || st.UserUploaded != 199 || st.UserDownloaded != 100 {
		t.Fatal(st, err)
	}
	p.MemberCount.Uploaded = "invalid"
	if _, err := profileStatus(p); err == nil {
		t.Fatal("invalid total")
	}
}
