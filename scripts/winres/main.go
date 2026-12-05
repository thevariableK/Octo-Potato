// Command winres writes the Windows resources built into potato.exe and
// potato-ui.exe: potato's icon and the file's version details, which
// Explorer, the taskbar, Task Manager and notifications show. Release and
// CI builds run it before go build:
//
//	go run ./scripts/winres -o cmd/potato-ui/rsrc_windows_amd64.syso \
//	    -description Potato -file potato-ui.exe -version v0.1.0
//
// go build links a .syso file in the package's folder into the program.
// The file is generated, never committed (.gitignore): the repository
// takes no binaries.
package main

import (
	"errors"
	"flag"
	"fmt"
	"image"
	"os"
	"regexp"
	"strconv"

	"github.com/tc-hib/winres"
	"github.com/tc-hib/winres/version"
	"github.com/thevariableK/Octo-Potato/internal/potatoicon"
)

// iconID is the icon's resource ID. Wails takes a window's icon from ID
// 3; Explorer and a potato:// link's icon take the first icon, the only
// one here.
const iconID = 3

func main() {
	out := flag.String("o", "", "the .syso file to write")
	arch := flag.String("arch", "amd64", "the architecture: 386, amd64, arm or arm64")
	description := flag.String("description", "", "the file's description, which Task Manager shows")
	file := flag.String("file", "", "the executable's file name")
	build := flag.String("version", "", "the build, as -X main.version sets it")
	flag.Parse()
	if err := run(*out, winres.Arch(*arch), *description, *file, *build); err != nil {
		fmt.Fprintln(os.Stderr, "winres:", err)
		os.Exit(1)
	}
}

func run(out string, arch winres.Arch, description, file, build string) error {
	if out == "" || description == "" || file == "" {
		return errors.New("-o, -description and -file are required")
	}
	rs, err := resources(description, file, build)
	if err != nil {
		return err
	}
	f, err := os.Create(out)
	if err != nil {
		return err
	}
	if err := rs.WriteObject(f, arch); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// resources is the icon and version details for one executable.
func resources(description, file, build string) (*winres.ResourceSet, error) {
	var images []image.Image
	for _, size := range potatoicon.Sizes {
		images = append(images, potatoicon.Image(size))
	}
	icon, err := winres.NewIconFromImages(images)
	if err != nil {
		return nil, err
	}
	rs := &winres.ResourceSet{}
	if err := rs.SetIcon(winres.ID(iconID), icon); err != nil {
		return nil, err
	}
	vi, err := versionInfo(description, file, build)
	if err != nil {
		return nil, err
	}
	rs.SetVersionInfo(vi)
	return rs, nil
}

// versionInfo is the version details Explorer's Details tab and Task
// Manager show.
func versionInfo(description, file, build string) (version.Info, error) {
	var vi version.Info
	for key, value := range map[string]string{
		version.ProductName:      "Potato",
		version.FileDescription:  description,
		version.OriginalFilename: file,
		version.InternalName:     file,
	} {
		if err := vi.Set(version.LangDefault, key, value); err != nil {
			return vi, err
		}
	}
	// The numeric versions take numbers only: a release tag's, or zeros
	// for a CI or local build. SetProductVersion also writes the product
	// version's text, which is then set to the build as `potato version`
	// prints it.
	numeric := numericVersion(build)
	vi.SetFileVersion(numeric)
	vi.SetProductVersion(numeric)
	if build != "" {
		if err := vi.Set(version.LangDefault, version.ProductVersion, build); err != nil {
			return vi, err
		}
	}
	return vi, nil
}

// tagPattern is a release tag, or a pre-release's (v0.1.0-rc.1).
var tagPattern = regexp.MustCompile(`^v(\d{1,5})\.(\d{1,5})\.(\d{1,5})(?:-[0-9A-Za-z.-]+)?$`)

// numericVersion is a release tag's version as Windows writes it
// (v1.2.3 and v1.2.3-rc.1 are 1.2.3.0; the product version's text tells
// them apart); any other build, or a part over the 65535 the field
// holds, is 0.0.0.0.
func numericVersion(build string) string {
	m := tagPattern.FindStringSubmatch(build)
	if m == nil {
		return "0.0.0.0"
	}
	var n [3]uint64
	for i := range n {
		v, err := strconv.ParseUint(m[i+1], 10, 16)
		if err != nil {
			return "0.0.0.0"
		}
		n[i] = v
	}
	return fmt.Sprintf("%d.%d.%d.0", n[0], n[1], n[2])
}
