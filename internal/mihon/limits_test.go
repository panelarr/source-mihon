// SPDX-License-Identifier: GPL-3.0-or-later

package mihon

import "testing"

// TestSyncTimeoutFitsDownloads checks the declared limit of a plugin.sync run:
// a run may download several stores or extensions, each as slowly as a
// download is allowed to be, so the limit must leave room for that.
func TestSyncTimeoutFitsDownloads(t *testing.T) {
	const downloads = 5
	if syncTimeout < downloads*downloadTimeout {
		t.Fatalf("plugin.sync may run for %v, less than %d downloads of %v", syncTimeout, downloads, downloadTimeout)
	}
}
