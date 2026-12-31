# Using your tenant and account

A tenant is the workspace that owns your team’s Jobs and other business resources. These steps use tenant MVP mode with local accounts. Screenshots show example data.

## Sign in for the first time

Choose your console according to the account you received.

| Who is signing in | Entry | What you can do |
| --- | --- | --- |
| Platform operator, for example `admin` | Admin console at `/admin` | Provision tenants and their first administrators, manage Domains and allocate infrastructure. |
| Tenant administrator | Platform console at `/` | Create member accounts, manage administrator roles and submit Jobs using resources allocated to the tenant. |
| Regular member | Platform console at `/` | View the tenant and its members, manage your own account and submit Jobs using allocated resources. An account assigned the read-only Viewer role can only read tenant resources. |

The built-in `user` account starts as a regular member (`Member`) of the `default` tenant. Sign in at `/` and open **Users → Account Management** to check your role. Under **Access Control**, you can look up members. Creating accounts and managing memberships require a tenant administrator. The built-in `admin` account operates from `/admin`. Its platform access is independent of tenant memberships, and it does not appear in the tenant’s member list.

In tenant MVP mode, use the exact spelling of the tenant name, including capitalization. Sign in with the full account and initial password your administrator gave you, for example `AlexMorgan@RoboticsLab`. The built-in member can also use `user` for `user@default`. If the screen directs your operator account to the admin console, follow **Admin console** and sign in there.

New administrators and members enter their workspace immediately. If your operator reset your password, enter the temporary password in **Current password**, then enter and confirm a new password that meets the rules on screen. Select **Change password** to continue in the same tab.

![Password reset form with the current password, new password and confirmation](../images/ui/tenant/first-login-en.png)

If the account request fails, the console keeps your current URL and shows **Refresh**. Retry after connectivity or service recovers. An empty membership list or an explicit tenant requirement opens the no-tenant page.

## Enter your workspace

Select **Users** in the platform sidebar to expand **Account Management** and **Access Control**. **Account Management** opens by default. Check your tenant name and role under **Basic information**.

The sign-in account selects the workspace for this session. Members with existing memberships in several workspaces sign out and sign in with the appropriate `username@tenantname` to enter another workspace.

## Manage your account

Open **Users → Account Management** to view **Basic information**. On the left, **User information** shows your username, user ID and role. **Tenant information** shows the read-only tenant name and ID. Both IDs have copy buttons. Select **Edit username** to change the member name you use in this tenant. For example, after changing `alex` to `alex_lee` in `RoboticsLab`, sign in as `alex_lee@RoboticsLab`. The account’s user ID and member names in other tenants stay the same. There is a seven-day interval between name changes on the same account.

Under **Sign-in information** on the right, copy the sign-in account or select **Change password**. Enter the current password and the new password twice, then save.

![Account Management showing the account details and sign-in information](../images/ui/tenant/account-en.png)

![Change password dialog](../images/ui/tenant/password-change-en.png)

## Manage access within a tenant

Open **Users → Access Control** and search for a member of the workspace selected at sign-in. The available actions depend on your role.

![Access Control with the current tenant’s member list and membership actions](../images/ui/tenant/members-en.png)

- To onboard a new member, select **Create user**, enter a new username, enter and confirm the initial password, then submit. Choose a member name that is available in the current tenant. Other tenants can use the same name. The account joins this tenant as a regular member. Give the person their sign-in account and initial password through your team’s private channel. They sign in at `/` to enter the workspace.
- To delegate administration, choose **Make administrator** on the member’s row and confirm. In MVP mode a tenant can have one to five eligible administrators, including the first administrator. To step down or remove a colleague’s administrator role, select **Remove administrator** on the appropriate row and confirm. The action is disabled for the last administrator.

If **Create user** reports that the name is in use in this tenant, enter another username in the same dialog and submit again. The platform reserves `admin` in every tenant. Choose another name when creating a user.

If you lose tenant administrator access while **Create user** is open, the Gateway rejects the submission and the console explains that you lack permission. Select **Refresh** or close the notice to reload your permissions. Ask a tenant administrator to create the user.

Usernames start with a letter, contain up to 31 letters, digits, or underscores, and passwords are 8 to 20 characters with at least three of uppercase letters, lowercase letters, digits, and the special characters `.~!@#$%^&*-_+=`.

After a concurrent role change, refresh the list before retrying. Members can only change their own password.

![Create user dialog for creating a local account in the selected tenant](../images/ui/tenant/member-create-en.png)

## Check who can start or stop a Job

Open **Jobs** and use the **Creator** column to find work submitted by you or a teammate. Members of the same tenant can view and clone Jobs. In the platform console even a tenant administrator can start or stop only Jobs they created. Here AlexMorgan created the stopped Job and can select **Start** on its row. See [Submit and manage Jobs](jobs.md) to follow its state and inspect the Workers.

You can filter Jobs by **Creator**. The creator can start, stop, restart and delete their Jobs and open Worker terminals. The console uses the stable creator ID for these controls.

On another member’s Job details page, **Start** or **Stop**, **Restart**, and **Delete** are disabled and show a not-allowed cursor on hover. A wait cursor means an action is temporarily unavailable while an operation is in progress.

![Job list showing a stopped Job, its creator AlexMorgan and the enabled Start action](../images/ui/tenant/job-creator-en.png)

Platform operators can provision a workspace and its first administrator from the admin console. See [Tenant lifecycle operations](../admin-guide/tenant-operations.md).
