-- The Mac download: asks one question, then lets install.sh do the work.
-- For tests, DUNNETURNSTILE_SETUP=lan|no-lan|uninstall Contents/MacOS/applet goes the same way, but answers by itself.
property scripted : ""

on run
	set scripted to (system attribute "DUNNETURNSTILE_SETUP")
	if scripted is "" then
		my setUp()
	else
		try
			my setUp()
		on error why number code
			do shell script "echo " & quoted form of ("error " & code & ": " & why) & " > \"${TMPDIR:-/tmp}/dunneturnstile-setup-page\""
			error why number code
		end try
	end if
end run

on setUp()
	set here to POSIX path of (path to me) & "Contents/Resources/files/"
	set dataFolder to POSIX path of (path to home folder) & "Library/Application Support/DunneTurnstile"
	set isThere to (do shell script "test -e \"$HOME/.local/bin/dunneturnstile\" && echo yes || echo no")
	set sharedNow to (do shell script quoted form of (here & "dunneturnstile") & " share --show --data " & quoted form of dataFolder & " 2>/dev/null || echo off")
	if scripted is "" then activate
	if isThere is "yes" then
		if my askPerson("DunneTurnstile is already on this Mac. Update it, or remove it?", {"Cancel", "Remove", "Update"}, "Update") is "Remove" then
			do shell script quoted form of (here & "install.sh") & " --uninstall 2>&1"
			my askPerson("Removed. Your settings are kept, in case you install it again.", {"OK"}, "OK")
			return
		end if
	end if
	set usual to "No, only this Mac"
	if sharedNow is "on" then set usual to "Yes"
	set answer to my askPerson("DunneTurnstile lets programs take turns with this Mac's cores, memory and graphics." & return & return & "May other devices on your home network take turns here, such as an iPad? Each one needs a code from this Mac once.", {"Cancel", "No, only this Mac", "Yes"}, usual)
	set choice to " --no-lan"
	if answer is "Yes" then set choice to " --lan"
	try
		do shell script quoted form of (here & "install.sh") & choice & " 2>&1"
	on error why
		if scripted is not "" then error why
		display dialog "DunneTurnstile could not be installed." & return & return & why with title "DunneTurnstile" buttons {"OK"} default button "OK" with icon stop
		return
	end try
	set more to ""
	if answer is "Yes" then set more to " To add a device, click “Add a device” there."
	my askPerson("Installed. Your browser shows the status page next." & more, {"Open the page"}, "Open the page")
	set pagePort to (do shell script "sed -n 's/.*\"listen\": *\".*:\\([0-9]*\\)\".*/\\1/p' " & quoted form of (dataFolder & "/config.json") & " | head -1")
	if pagePort is "" then set pagePort to "7790"
	set pageAddress to "http://127.0.0.1:" & pagePort
	if scripted is "" then
		-- with a ticket, so that the page has the owner's controls
		do shell script "\"$HOME/.local/bin/dunneturnstile\" open --url " & quoted form of pageAddress
	else
		do shell script "curl -fsS --retry 5 --retry-connrefused -o /dev/null " & pageAddress & " && echo " & pageAddress & " > \"${TMPDIR:-/tmp}/dunneturnstile-setup-page\""
	end if
end setUp

-- Shows a question and gives the button that was clicked. Cancel ends the installer.
on askPerson(theText, choices, usual)
	if scripted is "" then
		if "Cancel" is in choices then return button returned of (display dialog theText with title "DunneTurnstile" buttons choices default button usual cancel button "Cancel")
		return button returned of (display dialog theText with title "DunneTurnstile" buttons choices default button usual)
	end if
	if "Remove" is in choices and scripted is "uninstall" then return "Remove"
	if "Yes" is in choices and scripted is "lan" then return "Yes"
	if "Yes" is in choices then return "No, only this Mac"
	return usual
end askPerson
