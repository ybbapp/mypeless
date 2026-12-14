//go:build !darwin

package native

import "errors"

func ICloudDrivePath() (string, error) { return "", errors.ErrUnsupported }
func DownloadICloudItem(string) error  { return errors.ErrUnsupported }
